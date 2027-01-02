// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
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
	"github.com/charmbracelet/log"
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

// initUploadBody is a workfort.hive.v1 InitDocumentAttachmentUploadRequest.
type initUploadBody struct {
	protoBody[hivev1.InitDocumentAttachmentUploadRequest, *hivev1.InitDocumentAttachmentUploadRequest]
}

func (b initUploadBody) Schema(r huma.Registry) *huma.Schema {
	return requireProps(b.protoBody.Schema(r), "filename", "size_bytes")
}

// commitUploadBody is a workfort.hive.v1 CommitDocumentAttachmentUploadRequest.
type commitUploadBody struct {
	protoBody[hivev1.CommitDocumentAttachmentUploadRequest, *hivev1.CommitDocumentAttachmentUploadRequest]
}

// initUploadAnswer is a workfort.hive.v1 InitDocumentAttachmentUploadResponse.
type initUploadAnswer struct {
	protoBody[hivev1.InitDocumentAttachmentUploadResponse, *hivev1.InitDocumentAttachmentUploadResponse]
}

func (b initUploadAnswer) MarshalJSON() ([]byte, error) { return wire.Marshal(b.Message()) }

type InitUploadInput struct {
	ID   string `path:"id" doc:"Document ID"`
	Body initUploadBody
}

type InitUploadOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         initUploadAnswer
}

type CommitUploadInput struct {
	ID       string `path:"id" doc:"Document ID"`
	UploadID string `path:"upload_id" doc:"Upload ID"`
	Body     *commitUploadBody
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
	ContentType        string `header:"Content-Type"`
	ContentLength      string `header:"Content-Length"`
	ContentDisposition string `header:"Content-Disposition"`
	ContentTypeOptions string `header:"X-Content-Type-Options"`
	ETag               string `header:"ETag"`
	CacheControl       string `header:"Cache-Control"`
	Location           string `header:"Location"`
	ReferrerPolicy     string `header:"Referrer-Policy"`
	Body               func(huma.Context)
}

// bodyOf answers with status and, unless f is nil, the size bytes of f, which
// it closes.
func bodyOf(status int, f io.ReadCloser, size int64) func(huma.Context) {
	return func(ctx huma.Context) {
		ctx.SetStatus(status)
		if f == nil {
			return
		}
		defer f.Close()
		// Too late for another status: with the Content-Length, the client sees
		// that the file is cut off.
		if _, err := io.CopyN(ctx.BodyWriter(), f, size); err != nil {
			log.Warn("attachment download: not completed", "err", err)
		}
	}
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

// errNoBlobStorage is the error for a file that is in no storage Hive has now.
func errNoBlobStorage(a *domain.DocumentAttachment) error {
	return fmt.Errorf("%w: attachment %s is in a storage that is not configured", domain.ErrObjectStorage, a.ID)
}

// openAttachment returns the file of a, unless that is in an object storage.
// The caller closes it.
func openAttachment(ctx context.Context, store domain.Store, objects *AttachmentObjects, a *domain.DocumentAttachment) (io.ReadCloser, error) {
	if a.StorageKey != "" {
		if objects == nil || objects.direct() {
			return nil, errNoBlobStorage(a)
		}
		return objects.open(ctx, a)
	}
	stored, err := store.GetDocumentAttachment(ctx, a.DocumentID, a.ID)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(stored.Data)), nil
}

// createAttachment stores a on doc for the caller and audits it. The caller
// must be authorized to change doc.
func createAttachment(ctx context.Context, store domain.Store, objects *AttachmentObjects, doc *domain.Document, a *domain.DocumentAttachmentData, limit int64) error {
	if err := domain.CheckAttachmentSize(int64(len(a.Data)), limit); err != nil {
		return err
	}
	a.ID, a.DocumentID, a.CreatedBy = NewID("att"), doc.ID, callerName(ctx)
	if err := objects.create(ctx, store, a); err != nil {
		return err
	}
	auditAttachmentCreate(ctx, store, doc, &a.DocumentAttachment)
	return nil
}

func auditAttachmentCreate(ctx context.Context, store domain.Store, doc *domain.Document, a *domain.DocumentAttachment) {
	auditAttachment(ctx, store, "document.attachment.create", doc, a.ID,
		"filename", a.Filename, "content_type", a.ContentType, "size_bytes", a.SizeBytes, "sha256", a.SHA256)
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

// dispositionOf is the Content-Disposition of a download of a. Only images are
// ever shown in place.
func dispositionOf(a *domain.DocumentAttachment, inline string) string {
	kind := "attachment"
	if show, _ := strconv.ParseBool(inline); show && domain.IsInlineImageType(a.ContentType) {
		kind = "inline"
	}
	return attachmentDisposition(kind, a.Filename)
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
	switch {
	case errors.Is(err, domain.ErrObjectStorage), errors.Is(err, domain.ErrObjectNotFound):
		// The cause names parts of the storage.
		log.Warn("attachment storage", "err", err)
		return huma.Error503ServiceUnavailable(domain.ErrObjectStorage.Error() + ": try again later")
	case errors.Is(err, domain.ErrUploadNotReceived), errors.Is(err, domain.ErrUploadChanged),
		errors.Is(err, domain.ErrAttachmentQuota), errors.Is(err, errDirectUploadOnly):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, domain.ErrUploadExpired):
		return huma.Error410Gone(err.Error())
	case errors.Is(err, errUploadRate):
		return huma.Error429TooManyRequests(err.Error())
	}
	return mapDomainErr(err)
}

// writableDocument returns document id if the caller may change its
// attachments.
func writableDocument(ctx context.Context, store domain.Store, authz *AuthzService, id string) (*domain.Document, error) {
	doc, err := authorizedDocument(ctx, store, authz, id, true)
	if err != nil {
		return nil, err
	}
	return doc, checkAttachmentWrite(ctx, store, doc)
}

// registerAttachmentUploadRoutes exposes direct uploads. Without an object storage they
// answer 405, as a Hive that doesn't have these routes does: clients then send
// the file to Hive.
func registerAttachmentUploadRoutes(api huma.API, store domain.Store, authz *AuthzService, objects *AttachmentObjects, limit int64) {
	tags := []string{"Documents"}
	unsupported := huma.NewError(http.StatusMethodNotAllowed,
		"this server has no object storage for attachments: send the file to POST /v1/documents/{id}/attachments")

	huma.Register(api, huma.Operation{
		OperationID: "init-document-attachment-upload",
		Method:      http.MethodPost,
		Path:        "/v1/documents/{id}/attachments/uploads",
		Summary:     "Start a direct upload of a file to a document",
		Description: fmt.Sprintf("Send the file to upload_url with exactly the given headers and without credentials, then commit the upload. "+
			"The file may have at most %d bytes (413). A document may have at most %d attachments and uploads in progress with %d bytes in total (409). "+
			"405: the server has no object storage; send the file to POST /v1/documents/{id}/attachments.",
			limit, domain.MaxDocumentAttachments, domain.MaxDocumentAttachmentBytes),
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *InitUploadInput) (*InitUploadOutput, error) {
		doc, err := writableDocument(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !objects.direct() {
			return nil, unsupported
		}
		in := input.Body.Message()
		u := &domain.AttachmentUpload{Filename: in.GetFilename(), ContentType: in.GetContentType(), SizeBytes: in.GetSizeBytes(), SHA256: in.GetSha256()}
		put, err := objects.start(ctx, store, doc, u, limit)
		if err != nil {
			return nil, attachmentErr(err)
		}
		out := &InitUploadOutput{CacheControl: "no-store"}
		out.Body.Msg = &hivev1.InitDocumentAttachmentUploadResponse{
			UploadId: u.ID, UploadUrl: put.URL, Method: put.Method, Headers: put.Headers, ExpiresAt: timestamppb.New(put.ExpiresAt),
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "commit-document-attachment-upload",
		Method:      http.MethodPost,
		Path:        "/v1/documents/{id}/attachments/uploads/{upload_id}/commit",
		Summary:     "Attach a directly uploaded file to its document",
		Description: "Only for the caller who started the upload. Sent again, it answers with the same attachment. " +
			"409: the file isn't uploaded yet, or changed during the commit. 410: the upload expired. " +
			"503: the storage can't be reached; the upload stays, so send the commit again.",
		Tags: tags,
	}, func(ctx context.Context, input *CommitUploadInput) (*AttachmentOutput, error) {
		doc, err := writableDocument(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !objects.direct() {
			return nil, unsupported
		}
		a, created, err := objects.commit(ctx, store, doc, input.UploadID)
		if err != nil {
			return nil, attachmentErr(err)
		}
		if created {
			auditAttachmentCreate(ctx, store, doc, a)
		}
		out := &AttachmentOutput{}
		out.Body.Msg = attachmentToProto(a)
		return out, nil
	})
}

// registerAttachmentRoutes exposes the files attached to documents. Reading
// and changing them needs the rights to read and change the document. With an
// object storage, files never pass through Hive.
func registerAttachmentRoutes(api huma.API, store domain.Store, authz *AuthzService, objects *AttachmentObjects, limit int64) {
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
		doc, err := writableDocument(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if objects.direct() { // before the file is read
			return nil, attachmentErr(errDirectUploadOnly)
		}
		a, err := readAttachmentForm(input.w, input.r, limit)
		if err != nil {
			return nil, attachmentErr(err)
		}
		if err := createAttachment(ctx, store, objects, doc, a, limit); err != nil {
			return nil, attachmentErr(err)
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
		Description: "The bytes of the file. The ETag is its SHA-256 digest; send it in If-None-Match to get 304. " +
			"For a file in an object storage, 307 to a short-lived URL: request it without credentials, and never keep it.",
		Tags: tags,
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
		if info.StorageKey != "" && objects == nil {
			return nil, attachmentErr(errNoBlobStorage(info))
		}
		if info.StorageKey != "" && objects.direct() {
			location, err := objects.storage.PresignGet(ctx, info.StorageKey, info.ContentType, dispositionOf(info, input.Inline))
			if err != nil {
				return nil, attachmentErr(err)
			}
			return &AttachmentDownloadOutput{
				Location: location, CacheControl: "no-store", ReferrerPolicy: "no-referrer",
				Body: bodyOf(http.StatusTemporaryRedirect, nil, 0),
			}, nil
		}
		out := &AttachmentDownloadOutput{
			ETag:         `"` + info.SHA256 + `"`,
			CacheControl: "private, max-age=3600", ContentTypeOptions: "nosniff",
		}
		if etagMatches(input.IfNoneMatch, info.SHA256) {
			out.Body = bodyOf(http.StatusNotModified, nil, 0)
			return out, nil
		}
		f, err := openAttachment(ctx, store, objects, info)
		if err != nil {
			return nil, attachmentErr(err)
		}
		out.ContentType, out.ContentLength = info.ContentType, strconv.FormatInt(info.SizeBytes, 10)
		out.ContentDisposition = dispositionOf(info, input.Inline)
		out.Body = bodyOf(http.StatusOK, f, info.SizeBytes)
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
		doc, err := writableDocument(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, mapDomainErr(deleteAttachment(ctx, store, doc, input.AttachmentID))
	})
}
