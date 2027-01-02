// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/internal/domain"
)

// maxToolAttachmentBytes is the largest file get_document_attachment returns.
const maxToolAttachmentBytes = 2 << 20

// Values of the encoding of file content in the attachment tools.
const (
	encodingText   = "text"
	encodingBase64 = "base64"
)

type attachmentInfoResponse struct {
	ID          string    `json:"id"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	SHA256      string    `json:"sha256"` // empty when nobody verified it
	CreatedBy   string    `json:"created_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type attachmentContentResponse struct {
	attachmentInfoResponse
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
}

func toAttachmentInfo(a *domain.DocumentAttachment) attachmentInfoResponse {
	return attachmentInfoResponse{
		ID: a.ID, Filename: a.Filename, ContentType: a.ContentType, SizeBytes: a.SizeBytes,
		SHA256: a.SHA256, CreatedBy: a.CreatedBy, CreatedAt: a.CreatedAt,
	}
}

func attachmentInfos(list []*domain.DocumentAttachment) []attachmentInfoResponse {
	out := make([]attachmentInfoResponse, len(list))
	for i, a := range list {
		out[i] = toAttachmentInfo(a)
	}
	return out
}

func registerAttachmentTools(s *server.MCPServer, deps MCPDeps) {
	document := mcp.WithString("document_id", mcp.Required(), mcp.Description("Document ID"))
	attachment := mcp.WithString("attachment_id", mcp.Required(), mcp.Description("Attachment ID (att_...)"))
	s.AddTool(
		mcp.NewTool("list_document_attachments",
			mcp.WithDescription("List the files attached to a memory or role document you may read, oldest first and without content."),
			document,
		),
		attachmentTool(deps, false, listAttachmentsTool),
	)
	s.AddTool(
		mcp.NewTool("get_document_attachment",
			mcp.WithDescription("Get a file attached to a document. encoding says whether content is the text itself or base64. Files over 2 MiB are refused: download them with 'hive memory attachments get'."),
			document, attachment,
		),
		attachmentTool(deps, false, getAttachmentTool),
	)
	s.AddTool(
		mcp.NewTool("upload_document_attachment",
			mcp.WithDescription("Attach a file to a document you may write. Upload files from disk with 'hive memory attachments add' instead of copying them into content."),
			document,
			mcp.WithString("filename", mcp.Required(), mcp.Description("File name, without a path")),
			mcp.WithString("content", mcp.Required(), mcp.Description("File content, as encoding says")),
			mcp.WithString("encoding", mcp.Description("text (UTF-8, the default) or base64 (binary files)"), mcp.Enum(encodingText, encodingBase64)),
			mcp.WithString("content_type", mcp.Description("MIME type (default: detected)")),
		),
		attachmentTool(deps, true, uploadAttachmentTool),
	)
	s.AddTool(
		mcp.NewTool("delete_document_attachment",
			mcp.WithDescription("Delete a file attached to a document you may write."),
			document, attachment,
		),
		attachmentTool(deps, true, deleteAttachmentTool),
	)
}

// attachmentTool resolves the agent and the document of an attachment tool
// call, checks that the agent may read or, with write, change it, and runs fn.
func attachmentTool(deps MCPDeps, write bool, fn func(context.Context, MCPDeps, *domain.Document, mcp.CallToolRequest) (*mcp.CallToolResult, error)) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		perm := "memory:read"
		if write {
			perm = "memory:write"
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, perm, ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		id, err := request.RequireString("document_id")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: document_id"), nil
		}
		doc, errRes := attachmentDoc(ctx, deps, agent, id, write)
		if errRes != nil {
			return errRes, nil
		}
		if write {
			if err := checkAttachmentWrite(ctx, deps.Store, doc); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
		}
		return fn(ctx, deps, doc, request)
	}
}

// attachmentDoc is memoryDoc that also allows role documents, by their REST
// rules.
func attachmentDoc(ctx context.Context, deps MCPDeps, agent *domain.Agent, id string, write bool) (*domain.Document, *mcp.CallToolResult) {
	doc, err := deps.Store.GetDocument(ctx, id)
	if err != nil || doc.Kind != domain.DocumentKindRole {
		return memoryDoc(ctx, deps, agent, id, write)
	}
	if err := authorizeDocument(ctx, deps.Store, deps.Authz, doc, write); err != nil {
		if !errors.Is(err, domain.ErrPermissionDenied) {
			return nil, errResult("authorize document failed", err)
		}
		return nil, mcp.NewToolResultError(err.Error())
	}
	return doc, nil
}

func listAttachmentsTool(ctx context.Context, deps MCPDeps, doc *domain.Document, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	list, err := deps.Store.ListDocumentAttachments(ctx, doc.ID)
	if err != nil {
		return errResult("list attachments failed", err), nil
	}
	return jsonResult(attachmentInfos(list))
}

func getAttachmentTool(ctx context.Context, deps MCPDeps, doc *domain.Document, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, err := request.RequireString("attachment_id")
	if err != nil {
		return mcp.NewToolResultError("missing required parameter: attachment_id"), nil
	}
	info, err := attachmentInfo(ctx, deps.Store, doc.ID, id)
	if err != nil {
		return errResult("get attachment failed", err), nil
	}
	noun := "memory"
	if doc.Kind == domain.DocumentKindRole {
		noun = "docs"
	}
	if info.StorageKey != "" && deps.AttachmentObjects.direct() {
		return mcp.NewToolResultError(fmt.Sprintf("%s is in an object storage, which this tool can't read: download it with 'hive %s attachments get %s %s'",
			info.Filename, noun, doc.ID, info.ID)), nil
	}
	if info.SizeBytes > maxToolAttachmentBytes {
		return mcp.NewToolResultError(fmt.Sprintf("%s has %d bytes, more than the %d this tool returns: download it with 'hive %s attachments get %s %s'",
			info.Filename, info.SizeBytes, maxToolAttachmentBytes, noun, doc.ID, info.ID)), nil
	}
	f, err := openAttachment(ctx, deps.Store, deps.AttachmentObjects, info)
	if err != nil {
		return errResult("get attachment failed", err), nil
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return errResult("get attachment failed", err), nil
	}
	resp := attachmentContentResponse{attachmentInfoResponse: toAttachmentInfo(info), Encoding: encodingText, Content: string(data)}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		resp.Encoding, resp.Content = encodingBase64, base64.StdEncoding.EncodeToString(data)
	}
	return jsonResult(resp)
}

func uploadAttachmentTool(ctx context.Context, deps MCPDeps, doc *domain.Document, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if deps.AttachmentObjects.direct() {
		return errResult("upload attachment failed", errDirectUploadOnly), nil
	}
	filename, err := request.RequireString("filename")
	if err != nil {
		return mcp.NewToolResultError("missing required parameter: filename"), nil
	}
	content, err := request.RequireString("content")
	if err != nil {
		return mcp.NewToolResultError("missing required parameter: content"), nil
	}
	data := []byte(content)
	switch encoding := request.GetString("encoding", encodingText); encoding {
	case encodingText, "":
	case encodingBase64:
		if data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(content)); err != nil {
			return mcp.NewToolResultError("content is not valid base64"), nil
		}
	default:
		return mcp.NewToolResultError(fmt.Sprintf("invalid encoding %q: must be text or base64", encoding)), nil
	}
	a := &domain.DocumentAttachmentData{
		DocumentAttachment: domain.DocumentAttachment{Filename: filename, ContentType: request.GetString("content_type", "")},
		Data:               data,
	}
	if err := createAttachment(ctx, deps.Store, deps.AttachmentObjects, doc, a, maxAttachmentBytes(deps.MaxAttachmentBytes)); err != nil {
		return errResult("upload attachment failed", err), nil
	}
	return jsonResult(toAttachmentInfo(&a.DocumentAttachment))
}

func deleteAttachmentTool(ctx context.Context, deps MCPDeps, doc *domain.Document, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, err := request.RequireString("attachment_id")
	if err != nil {
		return mcp.NewToolResultError("missing required parameter: attachment_id"), nil
	}
	if err := deleteAttachment(ctx, deps.Store, doc, id); err != nil {
		return errResult("delete attachment failed", err), nil
	}
	return mcp.NewToolResultText("attachment deleted"), nil
}
