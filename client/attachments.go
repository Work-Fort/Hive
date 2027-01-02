// SPDX-License-Identifier: Apache-2.0
package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
)

// attachmentTimeout replaces the default request timeout for transferring
// files. A timeout set with WithHTTPClient is kept.
const attachmentTimeout = 5 * time.Minute

// A commit of a direct upload is sent at most commitAttempts times.
const (
	commitAttempts  = 3
	commitRetryWait = 500 * time.Millisecond
)

// fromObjectStorage marks the headers of a file that transfer got from an
// object storage.
const fromObjectStorage = "X-Hive-Client-Object-Storage"

// AttachmentUpload is a file to attach to a document.
type AttachmentUpload struct {
	// Filename is stored without its directories.
	Filename string
	// ContentType is the MIME type; empty lets Hive detect it.
	ContentType string
	Data        []byte
}

// AttachmentDownload is a downloaded file.
type AttachmentDownload struct {
	Filename    string
	ContentType string
	// SHA256 is lowercase hex; empty when the server doesn't know it, as for
	// files in an object storage.
	SHA256 string
	Data   []byte
}

func attachmentsPath(documentID string) string {
	return "/v1/documents/" + url.PathEscape(documentID) + "/attachments"
}

// ListDocumentAttachments returns the files attached to a document, oldest
// first and without their bytes.
func (c *Client) ListDocumentAttachments(ctx context.Context, documentID string) ([]*hivev1.DocumentAttachment, error) {
	var out hivev1.ListDocumentAttachmentsResponse
	if err := c.doProto(ctx, http.MethodGet, attachmentsPath(documentID), nil, &out); err != nil {
		return nil, err
	}
	return out.GetAttachments(), nil
}

// UploadDocumentAttachment attaches a file to a document. ErrTooLarge when
// the file exceeds the server's limit, ErrConflict when the document has no
// room for it, ErrUnprocessable for an empty file or a bad name or type.
//
// It sends the file directly to the server's object storage, without the
// credentials of c, or to the server when that has no such storage.
func (c *Client) UploadDocumentAttachment(ctx context.Context, documentID string, f AttachmentUpload) (*hivev1.DocumentAttachment, error) {
	up, err := c.initAttachmentUpload(ctx, documentID, f)
	if err == nil {
		if err := c.putObject(ctx, up, f.Data); err != nil {
			return nil, err
		}
		return c.commitAttachmentUpload(ctx, documentID, up.GetUploadId())
	}
	// 405: no object storage, or a Hive from before direct uploads; 404 from a
	// gateway that doesn't know the route. An unknown document is not found
	// below either.
	if api, ok := errors.AsType[*APIError](err); !ok || (api.StatusCode != http.StatusMethodNotAllowed && api.StatusCode != http.StatusNotFound) {
		return nil, err
	}
	return c.uploadAttachmentForm(ctx, documentID, f)
}

func (c *Client) initAttachmentUpload(ctx context.Context, documentID string, f AttachmentUpload) (*hivev1.InitDocumentAttachmentUploadResponse, error) {
	sum := sha256.Sum256(f.Data)
	in := &hivev1.InitDocumentAttachmentUploadRequest{
		Filename: f.Filename, ContentType: f.ContentType, SizeBytes: int64(len(f.Data)), Sha256: hex.EncodeToString(sum[:]),
	}
	if in.ContentType == "" {
		// The server never sees the bytes, and takes the extension for a type
		// that they don't tell.
		if t := http.DetectContentType(f.Data); t != "application/octet-stream" && !strings.HasPrefix(t, "text/plain") && !strings.HasPrefix(t, "text/xml") {
			in.ContentType = t
		}
	}
	var out hivev1.InitDocumentAttachmentUploadResponse
	if err := c.doProto(ctx, http.MethodPost, attachmentsPath(documentID)+"/uploads", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// commitAttachmentUpload makes the attachment. It sends the commit again after
// a lost answer or a temporary failure, which never makes a second attachment.
func (c *Client) commitAttachmentUpload(ctx context.Context, documentID, uploadID string) (*hivev1.DocumentAttachment, error) {
	path := attachmentsPath(documentID) + "/uploads/" + url.PathEscape(uploadID) + "/commit"
	for attempt := 1; ; attempt++ {
		var out hivev1.DocumentAttachment
		err := c.doProto(ctx, http.MethodPost, path, &hivev1.CommitDocumentAttachmentUploadRequest{}, &out)
		if err == nil {
			return &out, nil
		}
		if api, ok := errors.AsType[*APIError](err); attempt == commitAttempts || (ok && api.StatusCode < 500) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(time.Duration(attempt) * commitRetryWait):
		}
	}
}

// objectClient sends requests to presigned URLs: with the transport of c, but
// never with its client certificate, and without following redirects.
func (c *Client) objectClient() *http.Client {
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		// The default, or one of the caller that may add credentials.
		tr = http.DefaultTransport.(*http.Transport)
	}
	tr = tr.Clone()
	if tr.TLSClientConfig != nil {
		tr.TLSClientConfig.Certificates, tr.TLSClientConfig.GetClientCertificate = nil, nil
	}
	tr.DisableKeepAlives = true // for one request
	timeout := c.http.Timeout
	if timeout == defaultTimeout {
		timeout = attachmentTimeout
	}
	return &http.Client{Transport: tr, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// putObject sends data to the presigned URL of up.
func (c *Client) putObject(ctx context.Context, up *hivev1.InitDocumentAttachmentUploadResponse, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, up.GetMethod(), up.GetUploadUrl(), bytes.NewReader(data))
	if err != nil {
		return errors.New("upload file: the server sent an unusable upload URL")
	}
	for k, v := range up.GetHeaders() {
		if !strings.EqualFold(k, "Content-Length") { // net/http takes it from the body
			req.Header.Set(k, v)
		}
	}
	resp, err := c.objectClient().Do(req)
	if err != nil {
		return fmt.Errorf("upload file: %w", withoutURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("upload file: the object storage answered %d", resp.StatusCode)
	}
	return nil
}

// getObject downloads from a presigned URL.
func (c *Client) getObject(ctx context.Context, location string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, nil, errors.New("download file: the server sent an unusable download URL")
	}
	resp, err := c.objectClient().Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("download file: %w", withoutURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("download file: the object storage answered %d", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("download file: %w", err)
	}
	return data, resp.Header, nil
}

// withoutURL is err without the presigned URL, which is a secret.
func withoutURL(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err
	}
	return err
}

// uploadAttachmentForm sends the file to Hive itself.
func (c *Client) uploadAttachmentForm(ctx context.Context, documentID string, f AttachmentUpload) (*hivev1.DocumentAttachment, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("filename", f.Filename); err != nil {
		return nil, fmt.Errorf("build form: %w", err)
	}
	if f.ContentType != "" {
		if err := form.WriteField("content_type", f.ContentType); err != nil {
			return nil, fmt.Errorf("build form: %w", err)
		}
	}
	// The exact name is in the filename field, so the part needs no escaping.
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="file"`},
		"Content-Type":        {"application/octet-stream"},
	})
	if err == nil {
		_, err = part.Write(f.Data)
	}
	if err == nil {
		err = form.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("build form: %w", err)
	}
	// With Expect, a refusal arrives before the file is sent, rather than as
	// a broken connection.
	raw, _, err := c.transfer(ctx, http.MethodPost, attachmentsPath(documentID), http.Header{
		"Content-Type": {form.FormDataContentType()}, "Accept": {"application/json"}, "Expect": {"100-continue"},
	}, &body)
	if err != nil {
		return nil, err
	}
	var out hivev1.DocumentAttachment
	if err := wire.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &out, nil
}

// DownloadDocumentAttachment returns a file attached to a document. Its
// Filename comes from the server: take its base name before writing it to disk.
func (c *Client) DownloadDocumentAttachment(ctx context.Context, documentID, attachmentID string) (*AttachmentDownload, error) {
	data, header, err := c.transfer(ctx, http.MethodGet, attachmentsPath(documentID)+"/"+url.PathEscape(attachmentID), nil, nil)
	if err != nil {
		return nil, err
	}
	out := &AttachmentDownload{
		ContentType: header.Get("Content-Type"), SHA256: strings.Trim(header.Get("ETag"), `"`), Data: data,
	}
	if header.Get(fromObjectStorage) != "" {
		out.SHA256 = "" // an object storage's ETag is no digest
	}
	if _, params, err := mime.ParseMediaType(header.Get("Content-Disposition")); err == nil {
		out.Filename = params["filename"]
	}
	return out, nil
}

// DeleteDocumentAttachment deletes a file attached to a document.
func (c *Client) DeleteDocumentAttachment(ctx context.Context, documentID, attachmentID string) error {
	return c.do(ctx, http.MethodDelete, attachmentsPath(documentID)+"/"+url.PathEscape(attachmentID), nil, nil)
}

// transfer sends a request whose request or response body is a file, and
// returns the response body as it is.
func (c *Client) transfer(ctx context.Context, method, path string, header http.Header, body io.Reader) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, nil, fmt.Errorf("build request: %w", err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	hc := c.http
	if hc.Timeout == defaultTimeout {
		hc.Timeout = attachmentTimeout
	}
	// net/http would send the token along to the object storage when that is on
	// the same host or below it.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()
	if location := resp.Header.Get("Location"); method == http.MethodGet && resp.StatusCode == http.StatusTemporaryRedirect && location != "" {
		data, header, err := c.getObject(ctx, location)
		if err != nil {
			return nil, nil, err
		}
		header.Set(fromObjectStorage, "1")
		return data, header, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, nil, decodeAPIError(resp)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("read response: %w", err)
	}
	return data, resp.Header, nil
}
