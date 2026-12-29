// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	// attachmentFormOverhead is what an upload may have besides the file:
	// part headers, boundaries and the text fields.
	attachmentFormOverhead = 64 << 10
	// attachmentFieldBytes bounds each text field of an upload.
	attachmentFieldBytes = 4 << 10
	// attachmentTransferTime replaces the server's read and write timeouts,
	// which are meant for small JSON bodies, while a file is transferred.
	attachmentTransferTime = 5 * time.Minute
)

// inlineAttachmentTypes are the only types a browser may show in place. Types
// that can carry scripts (SVG, HTML, XML, PDF) must never be added.
var inlineAttachmentTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true,
}

// attachmentBody is a workfort.hive.v1 DocumentAttachment.
type attachmentBody struct {
	protoBody[hivev1.DocumentAttachment, *hivev1.DocumentAttachment]
}

func (b attachmentBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.Message()) }

// attachmentsBody is a workfort.hive.v1 ListDocumentAttachmentsResponse.
type attachmentsBody struct {
	protoBody[hivev1.ListDocumentAttachmentsResponse, *hivev1.ListDocumentAttachmentsResponse]
}

func (b attachmentsBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.Message()) }

type AttachmentOutput struct {
	Body attachmentBody
}

type AttachmentListOutput struct {
	Body attachmentsBody
}

// AttachmentUploadInput gives the handler the request itself, so that it can
// authorize the caller before it reads the file.
type AttachmentUploadInput struct {
	ID string `path:"id" doc:"Document ID"`

	r *http.Request
	w http.ResponseWriter
}

func (i *AttachmentUploadInput) Resolve(ctx huma.Context) []error {
	i.r, i.w = humago.Unwrap(ctx)
	return nil
}

type AttachmentPathInput struct {
	ID           string `path:"id" doc:"Document ID"`
	AttachmentID string `path:"att_id" doc:"Attachment ID"`
}

type AttachmentDownloadInput struct {
	AttachmentPathInput
	Inline      string `query:"inline" doc:"1 to show PNG, JPEG, WebP and GIF images in the browser; ignored for other types"`
	IfNoneMatch string `header:"If-None-Match" doc:"ETag of a previous answer; 304 when unchanged"`

	w http.ResponseWriter
}

func (i *AttachmentDownloadInput) Resolve(ctx huma.Context) []error {
	_, i.w = humago.Unwrap(ctx)
	return nil
}

type AttachmentDownloadOutput struct {
	Status             int
	ContentType        string `header:"Content-Type"`
	ContentLength      string `header:"Content-Length"`
	ContentDisposition string `header:"Content-Disposition"`
	ContentTypeOptions string `header:"X-Content-Type-Options"`
	ETag               string `header:"ETag"`
	CacheControl       string `header:"Cache-Control"`
	Body               []byte
}

func attachmentToProto(a *domain.DocumentAttachment) *hivev1.DocumentAttachment {
	return &hivev1.DocumentAttachment{
		Id: a.ID, DocumentId: a.DocumentID, Filename: a.Filename, ContentType: a.ContentType,
		SizeBytes: a.SizeBytes, Sha256: a.SHA256, CreatedBy: a.CreatedBy, CreatedAt: timestamppb.New(a.CreatedAt),
	}
}

func attachmentsToProto(list []*domain.DocumentAttachment) *hivev1.ListDocumentAttachmentsResponse {
	out := &hivev1.ListDocumentAttachmentsResponse{}
	for _, a := range list {
		out.Attachments = append(out.Attachments, attachmentToProto(a))
	}
	return out
}

// maxAttachmentBytes is the configured size limit of a file, or the default.
func maxAttachmentBytes(configured int64) int64 {
	if configured > 0 {
		return configured
	}
	return domain.DefaultMaxAttachmentBytes
}

// checkAttachmentWrite refuses changes to the attachments of doc that its
// text would refuse too: built-in role documents, and memory while memory is
// off.
func checkAttachmentWrite(ctx context.Context, store domain.Store, doc *domain.Document) error {
	if err := refuseBuiltinDocument(ctx, store, doc); err != nil {
		return err
	}
	if s, ok := store.(memorySwitchStore); ok {
		return s.checkSwitch(ctx, doc)
	}
	return nil
}

// attachmentInfo returns attachment id of documentID without its bytes.
func attachmentInfo(ctx context.Context, store domain.Store, documentID, id string) (*domain.DocumentAttachment, error) {
	list, err := store.ListDocumentAttachments(ctx, documentID)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		if a.ID == id {
			return a, nil
		}
	}
	return nil, fmt.Errorf("%w: attachment %q of document %q", domain.ErrNotFound, id, documentID)
}

// createAttachment stores a on doc for the caller and audits it. The caller
// must be authorized to change doc.
func createAttachment(ctx context.Context, store domain.Store, doc *domain.Document, a *domain.DocumentAttachmentData, limit int64) error {
	if err := domain.CheckAttachmentSize(int64(len(a.Data)), limit); err != nil {
		return err
	}
	a.ID, a.DocumentID, a.CreatedBy = NewID("att"), doc.ID, callerName(ctx)
	if err := store.CreateDocumentAttachment(ctx, a); err != nil {
		return err
	}
	auditAttachment(ctx, store, "document.attachment.create", doc, a.ID,
		"filename", a.Filename, "content_type", a.ContentType, "size_bytes", a.SizeBytes, "sha256", a.SHA256)
	return nil
}

// deleteAttachment deletes attachment id of doc and audits it. The caller
// must be authorized to change doc.
func deleteAttachment(ctx context.Context, store domain.Store, doc *domain.Document, id string) error {
	if err := store.DeleteDocumentAttachment(ctx, doc.ID, id); err != nil {
		return err
	}
	auditAttachment(ctx, store, "document.attachment.delete", doc, id)
	return nil
}

func auditAttachment(ctx context.Context, store domain.Store, action string, doc *domain.Document, id string, extra ...any) {
	teamID := doc.TeamID
	if teamID == "" {
		teamID = documentTeam(ctx, store, doc)
	}
	auditTeam(ctx, action, teamID, "", append([]any{
		"document_id", doc.ID, "kind", string(doc.Kind), "attachment_id", id,
	}, extra...)...)
}

// attachmentDisposition is the Content-Disposition of a file: an ASCII name
// for every client, and the exact one (RFC 6266) when that differs.
func attachmentDisposition(kind, filename string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, filename)
	out := kind + `; filename="` + ascii + `"`
	if ascii != filename {
		out += "; filename*=UTF-8''" + strings.ReplaceAll(url.QueryEscape(filename), "+", "%20")
	}
	return out
}

// readAttachmentForm reads the multipart form of an upload with a file of at
// most limit bytes.
func readAttachmentForm(w http.ResponseWriter, r *http.Request, limit int64) (*domain.DocumentAttachmentData, error) {
	tooLarge := domain.CheckAttachmentSize(limit+1, limit)
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "multipart/form-data" {
		return nil, huma.Error415UnsupportedMediaType("send the file as multipart/form-data")
	}
	if r.ContentLength > limit+attachmentFormOverhead {
		return nil, tooLarge
	}
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(attachmentTransferTime)
	_ = rc.SetReadDeadline(deadline) // not supported by test recorders
	_ = rc.SetWriteDeadline(deadline)
	r.Body = http.MaxBytesReader(w, r.Body, limit+attachmentFormOverhead)

	readErr := func(err error) error {
		var tooMany *http.MaxBytesError
		if errors.As(err, &tooMany) {
			return tooLarge
		}
		return huma.Error400BadRequest("the multipart form cannot be read")
	}
	form, err := r.MultipartReader()
	if err != nil {
		return nil, readErr(err)
	}
	a := &domain.DocumentAttachmentData{}
	var partName, partType string
	hasFile := false
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, readErr(err)
		}
		switch field := part.FormName(); field {
		case "file":
			if hasFile {
				return nil, huma.Error422UnprocessableEntity("send one file per request")
			}
			hasFile = true
			partName, partType = part.FileName(), part.Header.Get("Content-Type")
			if a.Data, err = io.ReadAll(io.LimitReader(part, limit+1)); err != nil {
				return nil, readErr(err)
			}
			if err := domain.CheckAttachmentSize(int64(len(a.Data)), limit); err != nil {
				return nil, err
			}
		case "filename", "content_type":
			v, err := io.ReadAll(io.LimitReader(part, attachmentFieldBytes+1))
			if err != nil {
				return nil, readErr(err)
			}
			if len(v) > attachmentFieldBytes {
				return nil, huma.Error422UnprocessableEntity("the " + field + " field is too long")
			}
			if field == "filename" {
				a.Filename = string(v)
			} else {
				a.ContentType = string(v)
			}
		}
	}
	if !hasFile {
		return nil, huma.Error422UnprocessableEntity("the form has no file part")
	}
	if a.Filename == "" {
		a.Filename = partName
	}
	if a.ContentType == "" {
		a.ContentType = partType
	}
	return a, nil
}

// attachmentErr is mapDomainErr that keeps errors which are HTTP errors
// already.
func attachmentErr(err error) error {
	var status huma.StatusError
	if errors.As(err, &status) {
		return err
	}
	return mapDomainErr(err)
}

// registerAttachmentRoutes exposes the files attached to documents. Reading
// and changing them needs the rights to read and change the document.
func registerAttachmentRoutes(api huma.API, store domain.Store, authz *AuthzService, limit int64) {
	tags := []string{"Documents"}

	huma.Register(api, huma.Operation{
		OperationID: "list-document-attachments",
		Method:      http.MethodGet,
		Path:        "/v1/documents/{id}/attachments",
		Summary:     "List the files attached to a document",
		Description: "Oldest first, without their bytes. attachments is left out when the document has none.",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*AttachmentListOutput, error) {
		doc, err := authorizedDocument(ctx, store, authz, input.ID, false)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		list, err := store.ListDocumentAttachments(ctx, doc.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &AttachmentListOutput{}
		out.Body.Msg = attachmentsToProto(list)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "upload-document-attachment",
		Method:      http.MethodPost,
		Path:        "/v1/documents/{id}/attachments",
		Summary:     "Attach a file to a document",
		Description: fmt.Sprintf("The file may have at most %d bytes (413). A document may have at most %d attachments with %d bytes in total (409).",
			limit, domain.MaxDocumentAttachments, domain.MaxDocumentAttachmentBytes),
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *AttachmentUploadInput) (*AttachmentOutput, error) {
		doc, err := authorizedDocument(ctx, store, authz, input.ID, true)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := checkAttachmentWrite(ctx, store, doc); err != nil {
			return nil, mapDomainErr(err)
		}
		a, err := readAttachmentForm(input.w, input.r, limit)
		if err != nil {
			return nil, attachmentErr(err)
		}
		if err := createAttachment(ctx, store, doc, a, limit); err != nil {
			return nil, mapDomainErr(err)
		}
		out := &AttachmentOutput{}
		out.Body.Msg = attachmentToProto(&a.DocumentAttachment)
		return out, nil
	})

	// Only documented after registering: huma would read and validate the body
	// of an operation that has one, before the caller is authorized.
	api.OpenAPI().Paths["/v1/documents/{id}/attachments"].Post.RequestBody = &huma.RequestBody{
		Required: true,
		Content: map[string]*huma.MediaType{"multipart/form-data": {Schema: &huma.Schema{
			Type:     huma.TypeObject,
			Required: []string{"file"},
			Properties: map[string]*huma.Schema{
				"file":         {Type: huma.TypeString, Format: "binary", Description: "The file"},
				"filename":     {Type: huma.TypeString, Description: "Name to store; default: the name of the file part"},
				"content_type": {Type: huma.TypeString, Description: "MIME type; default: that of the file part, or detected"},
			},
		}}},
	}

	huma.Register(api, huma.Operation{
		OperationID: "download-document-attachment",
		Method:      http.MethodGet,
		Path:        "/v1/documents/{id}/attachments/{att_id}",
		Summary:     "Download a file attached to a document",
		Description: "The bytes of the file. The ETag is its SHA-256 digest; send it in If-None-Match to get 304.",
		Tags:        tags,
		Responses: map[string]*huma.Response{"200": {
			Description: "The file, with its own content type",
			Content: map[string]*huma.MediaType{"application/octet-stream": {
				Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"},
			}},
		}},
	}, func(ctx context.Context, input *AttachmentDownloadInput) (*AttachmentDownloadOutput, error) {
		doc, err := authorizedDocument(ctx, store, authz, input.ID, false)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		info, err := attachmentInfo(ctx, store, doc.ID, input.AttachmentID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &AttachmentDownloadOutput{
			Status: http.StatusOK, ETag: `"` + info.SHA256 + `"`,
			CacheControl: "private, max-age=3600", ContentTypeOptions: "nosniff",
		}
		if etagMatches(input.IfNoneMatch, info.SHA256) {
			out.Status = http.StatusNotModified
			return out, nil
		}
		a, err := store.GetDocumentAttachment(ctx, doc.ID, info.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		disposition := "attachment"
		if inline, _ := strconv.ParseBool(input.Inline); inline {
			if base, _, err := mime.ParseMediaType(a.ContentType); err == nil && inlineAttachmentTypes[base] {
				disposition = "inline"
			}
		}
		out.ContentType, out.ContentLength = a.ContentType, strconv.Itoa(len(a.Data))
		out.ContentDisposition = attachmentDisposition(disposition, a.Filename)
		out.Body = a.Data
		_ = http.NewResponseController(input.w).SetWriteDeadline(time.Now().Add(attachmentTransferTime))
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-document-attachment",
		Method:        http.MethodDelete,
		Path:          "/v1/documents/{id}/attachments/{att_id}",
		Summary:       "Delete a file attached to a document",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *AttachmentPathInput) (*struct{}, error) {
		doc, err := authorizedDocument(ctx, store, authz, input.ID, true)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := checkAttachmentWrite(ctx, store, doc); err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, mapDomainErr(deleteAttachment(ctx, store, doc, input.AttachmentID))
	})
}
