// SPDX-License-Identifier: Apache-2.0
package client

import (
	"bytes"
	"context"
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
	SHA256      string // lowercase hex
	Data        []byte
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
func (c *Client) UploadDocumentAttachment(ctx context.Context, documentID string, f AttachmentUpload) (*hivev1.DocumentAttachment, error) {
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
	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, nil, decodeAPIError(resp)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("read response: %w", err)
	}
	return data, resp.Header, nil
}
