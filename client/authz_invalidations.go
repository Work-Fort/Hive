// SPDX-License-Identifier: Apache-2.0
package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
)

// authzInvalidationSilence is how long a stream may send nothing, not even a
// keepalive, before it counts as lost.
const authzInvalidationSilence = 45 * time.Second

// maxAuthzInvalidationLine bounds one line of the stream.
const maxAuthzInvalidationLine = 64 << 10

// ErrAuthzInvalidationsSilent is the error of a stream that sent nothing for 45
// seconds.
var ErrAuthzInvalidationsSilent = errors.New("the authorization invalidation stream went silent")

// AuthzInvalidationStream reads the events of GET
// /v1/authz/invalidations/stream. Only Close may be called while Next runs.
type AuthzInvalidationStream struct {
	body    io.ReadCloser
	lines   *bufio.Scanner
	cancel  context.CancelCauseFunc
	ctx     context.Context
	silence time.Duration
	timer   *time.Timer
	close   func() error
}

// WatchAuthzInvalidations opens the feed of authorization changes after the
// position in req: epoch and seq of the last event taken, or epoch and
// high_water_seq of the last GAP. With an empty or nil req, or when Hive can't go
// on from there, the first event is a GAP. Only a service with a global authz:check
// may call it.
//
// An event is a hint to call CheckAuthz again and never an answer. The consumer
// has to fail closed: on an error of Next, on a GAP and on an event out of order it
// suspends everything that depends on an earlier answer, opens a new stream if
// needed, and only then checks again. See authz_invalidation.proto.
//
// The timeout of the client's http.Client doesn't apply. The stream ends with ctx or
// Close.
func (c *Client) WatchAuthzInvalidations(ctx context.Context, req *hivev1.StreamAuthzInvalidationsRequest) (*AuthzInvalidationStream, error) {
	return c.watchAuthzInvalidations(ctx, req, authzInvalidationSilence)
}

func (c *Client) watchAuthzInvalidations(ctx context.Context, in *hivev1.StreamAuthzInvalidationsRequest, silence time.Duration) (*AuthzInvalidationStream, error) {
	q := url.Values{}
	if in.GetAfterSeq() > 0 {
		q.Set("after_seq", strconv.FormatUint(in.GetAfterSeq(), 10))
	}
	if in.GetEpoch() != "" {
		q.Set("epoch", in.GetEpoch())
	}
	path := c.baseURL + "/v1/authz/invalidations/stream"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	ctx, cancel := context.WithCancelCause(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		cancel(nil)
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	timer := time.AfterFunc(silence, func() { cancel(ErrAuthzInvalidationsSilent) })
	fail := func(err error) (*AuthzInvalidationStream, error) {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		timer.Stop()
		cancel(nil)
		return nil, err
	}
	hc := c.http
	hc.Timeout = 0
	resp, err := hc.Do(req)
	if err != nil {
		return fail(fmt.Errorf("execute request: %w", err))
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return fail(decodeAPIError(resp))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		return fail(fmt.Errorf("the answer is %q, not an event stream", ct))
	}
	s := &AuthzInvalidationStream{body: resp.Body, lines: bufio.NewScanner(resp.Body), cancel: cancel, ctx: ctx, silence: silence, timer: timer}
	s.lines.Buffer(nil, maxAuthzInvalidationLine)
	s.close = sync.OnceValue(func() error {
		timer.Stop()
		cancel(nil)
		return resp.Body.Close()
	})
	return s, nil
}

// Next waits for the next event. After an error, io.EOF when Hive ended the
// stream included, the stream is lost.
func (s *AuthzInvalidationStream) Next() (*hivev1.AuthzInvalidationEvent, error) {
	var data []string
	for s.lines.Scan() {
		if s.ctx.Err() != nil {
			break
		}
		s.timer.Reset(s.silence)
		line := s.lines.Text()
		if line == "" {
			if data == nil {
				continue // the end of a comment
			}
			e := &hivev1.AuthzInvalidationEvent{}
			if err := wire.Unmarshal([]byte(strings.Join(data, "\n")), e); err != nil {
				_ = s.Close()
				return nil, fmt.Errorf("decode authz invalidation: %w", err)
			}
			return e, nil
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(v, " "))
		}
	}
	err := s.lines.Err()
	if cause := context.Cause(s.ctx); cause != nil {
		err = cause
	} else if err == nil {
		err = io.EOF
	}
	_ = s.Close()
	return nil, err
}

// Close ends the stream. It may be called more than once.
func (s *AuthzInvalidationStream) Close() error { return s.close() }
