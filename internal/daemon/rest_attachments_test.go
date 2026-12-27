// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"testing"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/charmbracelet/log"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const pngHeader = "\x89PNG\r\n\x1a\n"

// upload posts a form with a file part (left out when partName is "") and
// text fields.
func (e *dbPolicyEnv) upload(token, docID, partName, partType, data string, fields map[string]string) (int, []byte) {
	e.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if partName != "" {
		h := textproto.MIMEHeader{"Content-Disposition": {fmt.Sprintf("form-data; name=%q; filename=%q", "file", partName)}}
		if partType != "" {
			h.Set("Content-Type", partType)
		}
		w, err := form.CreatePart(h)
		if err != nil {
			e.t.Fatal(err)
		}
		_, _ = w.Write([]byte(data))
	}
	for k, v := range fields { // after the file: order must not matter
		_ = form.WriteField(k, v)
	}
	_ = form.Close()
	r := httptest.NewRequest(http.MethodPost, "/v1/documents/"+docID+"/attachments", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	return rr.Code, rr.Body.Bytes()
}

func (e *dbPolicyEnv) mustUpload(token, docID, name, contentType, data string) *hivev1.DocumentAttachment {
	e.t.Helper()
	code, out := e.upload(token, docID, name, contentType, data, nil)
	if code != http.StatusCreated {
		e.t.Fatalf("upload %s to %s as %s = %d (%s)", name, docID, token, code, out)
	}
	var a hivev1.DocumentAttachment
	if err := wire.Unmarshal(out, &a); err != nil {
		e.t.Fatal(err)
	}
	return &a
}

func (e *dbPolicyEnv) download(token, path, ifNoneMatch string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	if ifNoneMatch != "" {
		r.Header.Set("If-None-Match", ifNoneMatch)
	}
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	return rr
}

// attachmentDocs creates a document of every kind. The agent memory is
// agentA's, the shared memory team-a's.
func attachmentDocs(t *testing.T, e *dbPolicyEnv) map[domain.DocumentKind]string {
	t.Helper()
	ctx := context.Background()
	ann := domain.ActorNamed("ann")
	errs := []error{
		e.store.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
		e.store.CreateProject(ctx, &domain.Project{ID: "p1", Name: "sharkfin", TeamID: e.teamA.ID}),
	}
	ids := map[domain.DocumentKind]string{}
	for _, d := range []*domain.Document{
		{Kind: domain.DocumentKindRole, RoleID: "r1"},
		{Kind: domain.DocumentKindMemory, AgentID: e.agentA.ID},
		{Kind: domain.DocumentKindTeamMemory, TeamID: e.teamA.ID},
		{Kind: domain.DocumentKindProjectMemory, ProjectID: "p1"},
		{Kind: domain.DocumentKindOrgMemory},
	} {
		d.ID, d.Title, d.Content = "doc_"+string(d.Kind), "T", "text"
		ids[d.Kind] = d.ID
		errs = append(errs, e.store.CreateDocument(ctx, d, ann))
	}
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

func TestREST_Attachments(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		var logs bytes.Buffer
		log.SetOutput(&logs)
		t.Cleanup(func() { log.SetOutput(nil) })
		id := attachmentDocs(t, e)[domain.DocumentKindTeamMemory]
		base := "/v1/documents/" + id + "/attachments"

		if got := strings.TrimSpace(string(e.expect(http.StatusOK, http.MethodGet, base, "root-tok", nil))); got != "{}" {
			t.Errorf("empty list = %s", got)
		}
		data := pngHeader + "\x00\xff\x00"
		a := e.mustUpload("root-tok", id, "../x/Größe \"1\".png", "application/octet-stream", data)
		if !strings.HasPrefix(a.GetId(), "att_") || len(a.GetId()) != 20 || a.GetDocumentId() != id || a.GetContentType() != "image/png" ||
			a.GetSizeBytes() != int64(len(data)) || len(a.GetSha256()) != 64 || a.GetCreatedBy() != "root-admin" || a.GetCreatedAt() == nil {
			t.Errorf("created = %v", a)
		}
		code, out := e.upload("root-tok", id, "part.txt", "text/plain", "second", map[string]string{"filename": "notes.md", "content_type": "text/markdown"})
		if code != http.StatusCreated || !strings.Contains(string(out), `"notes.md"`) || !strings.Contains(string(out), `"text/markdown"`) {
			t.Errorf("fields do not win over the part: %d %s", code, out)
		}
		var list hivev1.ListDocumentAttachmentsResponse
		if err := wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, base, "root-tok", nil), &list); err != nil {
			t.Fatal(err)
		}
		if l := list.GetAttachments(); len(l) != 2 || l[0].GetId() != a.GetId() || l[1].GetFilename() != "notes.md" {
			t.Errorf("list = %v", l)
		}

		// Download, and the headers of it.
		rr := e.download("root-tok", base+"/"+a.GetId(), "")
		h := rr.Header()
		etag := `"` + a.GetSha256() + `"`
		if rr.Code != http.StatusOK || rr.Body.String() != data {
			t.Errorf("download = %d %q", rr.Code, rr.Body)
		}
		for k, want := range map[string]string{
			"Content-Type": "image/png", "Content-Length": fmt.Sprint(len(data)), "ETag": etag,
			"X-Content-Type-Options": "nosniff", "Cache-Control": "private, max-age=3600",
		} {
			if h.Get(k) != want {
				t.Errorf("%s = %q, want %q", k, h.Get(k), want)
			}
		}
		kind, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
		if err != nil || kind != "attachment" || params["filename"] != a.GetFilename() || a.GetFilename() != `Größe "1".png` {
			t.Errorf("disposition = %q (%v), stored name %q", h.Get("Content-Disposition"), err, a.GetFilename())
		}
		for match, want := range map[string]int{etag: 304, "W/" + etag: 304, `"x", ` + etag: 304, "*": 304, `"x"`: 200} {
			rr := e.download("root-tok", base+"/"+a.GetId(), match)
			if rr.Code != want || (want == 304 && (rr.Body.Len() != 0 || rr.Header().Get("ETag") != etag)) {
				t.Errorf("If-None-Match %s = %d, %d bytes", match, rr.Code, rr.Body.Len())
			}
		}

		// An attachment is only found through its own document.
		other := "/v1/documents/doc_org_memory/attachments/" + a.GetId()
		e.expect(http.StatusNotFound, http.MethodGet, other, "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodDelete, other, "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodGet, "/v1/documents/doc_none/attachments", "root-tok", nil)
		if code, _ := e.upload("root-tok", "doc_none", "a", "", "x", nil); code != http.StatusNotFound {
			t.Errorf("upload to an unknown document = %d", code)
		}

		e.expect(http.StatusNoContent, http.MethodDelete, base+"/"+a.GetId(), "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodGet, base+"/"+a.GetId(), "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodDelete, base+"/"+a.GetId(), "root-tok", nil)
		for _, action := range []string{"document.attachment.create", "document.attachment.delete"} {
			if !slices.ContainsFunc(strings.Split(logs.String(), "\n"), func(l string) bool {
				return strings.Contains(l, "action="+action) && strings.Contains(l, "actor=root-admin") &&
					strings.Contains(l, "attachment_id="+a.GetId()) && strings.Contains(l, "team_id="+e.teamA.ID)
			}) {
				t.Errorf("no audit line for %s in:\n%s", action, logs.String())
			}
		}
	})
}

// TestREST_Attachments_Inline checks that only raster images are ever shown
// in place.
func TestREST_Attachments_Inline(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	id := attachmentDocs(t, e)[domain.DocumentKindOrgMemory]
	for contentType, want := range map[string]string{
		"image/png": "inline", "image/jpeg": "inline", "image/webp": "inline", "image/gif": "inline", "IMAGE/PNG; a=b": "inline",
		"image/svg+xml": "attachment", "text/html": "attachment", "text/javascript": "attachment", "application/xml": "attachment",
		"application/pdf": "attachment", "text/plain": "attachment", "image/png+xml": "attachment",
	} {
		path := "/v1/documents/" + id + "/attachments/" + e.mustUpload("root-tok", id, "f", contentType, "<svg/>").GetId()
		for query, want := range map[string]string{"?inline=1": want, "": "attachment", "?inline=0": "attachment"} {
			h := e.download("root-tok", path+query, "").Header()
			if got, _, _ := strings.Cut(h.Get("Content-Disposition"), ";"); got != want || h.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s%s: %s, want %s", contentType, query, got, want)
			}
		}
	}
}

func TestREST_Attachments_Refused(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	id := attachmentDocs(t, e)[domain.DocumentKindOrgMemory]
	const limit = 100 << 10
	e.srv = NewServer(ServerConfig{OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: NewHealthService(), Store: e.store, MaxAttachmentBytes: limit})
	for _, c := range []struct {
		what, name, contentType, data string
		fields                        map[string]string
		want                          int
	}{
		{"at the limit", "a", "", strings.Repeat("x", limit), nil, http.StatusCreated},
		{"a byte over", "a", "", strings.Repeat("x", limit+1), nil, http.StatusRequestEntityTooLarge},
		{"far over", "a", "", strings.Repeat("x", 4*limit), nil, http.StatusRequestEntityTooLarge},
		{"empty", "a", "", "", nil, http.StatusUnprocessableEntity},
		{"no file", "", "", "", map[string]string{"filename": "a"}, http.StatusUnprocessableEntity},
		{"bad name", "a", "", "x", map[string]string{"filename": ".."}, http.StatusUnprocessableEntity},
		{"bad type", "a", "", "x", map[string]string{"content_type": "nope"}, http.StatusUnprocessableEntity},
		{"long field", "a", "", "x", map[string]string{"filename": strings.Repeat("x", 5000)}, http.StatusUnprocessableEntity},
	} {
		if code, out := e.upload("root-tok", id, c.name, c.contentType, c.data, c.fields); code != c.want {
			t.Errorf("%s = %d, want %d (%s)", c.what, code, c.want, out)
		}
	}
	e.expect(http.StatusUnsupportedMediaType, http.MethodPost, "/v1/documents/"+id+"/attachments", "root-tok", map[string]any{"file": "x"})

	// A body of unknown length is cut off too.
	r := httptest.NewRequest(http.MethodPost, "/v1/documents/"+id+"/attachments",
		strings.NewReader("--b\r\nContent-Disposition: form-data; name=\"other\"\r\n\r\n"+strings.Repeat("x", 4*limit)+"\r\n--b--\r\n"))
	r.ContentLength = -1
	r.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	r.Header.Set("Authorization", "Bearer root-tok")
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("chunked body = %d (%s)", rr.Code, rr.Body)
	}

	for i := 1; i < domain.MaxDocumentAttachments; i++ {
		e.mustUpload("root-tok", id, "a", "", "x")
	}
	if code, out := e.upload("root-tok", id, "a", "", "x", nil); code != http.StatusConflict || !strings.Contains(string(out), "at most 50 attachments") {
		t.Errorf("51st attachment = %d (%s)", code, out)
	}
}

// TestREST_Attachments_Authorization checks that attachments of every kind of
// document follow the rights to read and change the document.
func TestREST_Attachments_Authorization(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	docs := attachmentDocs(t, e)
	e.grant("carol", "team-a", "memory:read", "team:read")
	e.grant("carol", "*", "role:read")
	e.grant(e.agentA.ID, "self", "memory:read", "memory:write")
	for kind, id := range docs {
		base := "/v1/documents/" + id + "/attachments"
		att := e.mustUpload("root-tok", id, "a", "", "x").GetId()
		for _, tok := range []string{"carol-tok", "agent-tok", "reader-tok"} {
			// What the caller may do with the text, it may do with the files.
			read, _ := e.do(http.MethodGet, "/v1/documents/"+id, tok, nil)
			write, _ := e.do(http.MethodPut, "/v1/documents/"+id, tok, map[string]any{"title": "T", "content": "new"})
			if code, _ := e.do(http.MethodGet, base, tok, nil); code != read {
				t.Errorf("%s lists %s = %d, document %d", tok, kind, code, read)
			}
			if code, _ := e.do(http.MethodGet, base+"/"+att, tok, nil); code != read {
				t.Errorf("%s downloads %s = %d, document %d", tok, kind, code, read)
			}
			wantUpload, wantDelete := write, write
			if write == http.StatusOK {
				wantUpload, wantDelete = http.StatusCreated, http.StatusNoContent
			}
			if code, _ := e.upload(tok, id, "a", "", "x", nil); code != wantUpload {
				t.Errorf("%s uploads to %s = %d, want %d", tok, kind, code, wantUpload)
			}
			if code, _ := e.do(http.MethodDelete, base+"/"+att, tok, nil); code != wantDelete {
				t.Errorf("%s deletes from %s = %d, want %d", tok, kind, code, wantDelete)
			}
		}
	}
	// The comparison above is not between refusals only.
	e.expect(http.StatusOK, http.MethodGet, "/v1/documents/"+docs[domain.DocumentKindRole]+"/attachments", "carol-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/documents/"+docs[domain.DocumentKindMemory]+"/attachments", "reader-tok", nil)
	if code, _ := e.upload("agent-tok", docs[domain.DocumentKindMemory], "a", "", "x", nil); code != http.StatusCreated {
		t.Errorf("agent uploads to its own memory = %d", code)
	}
	if code, _ := e.upload("carol-tok", docs[domain.DocumentKindRole], "a", "", "x", nil); code != http.StatusForbidden {
		t.Errorf("reader uploads to a role document = %d", code)
	}
}

func TestREST_Attachments_MemoryOff(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	docs := attachmentDocs(t, e)
	atts := map[domain.DocumentKind]string{}
	for kind, id := range docs {
		atts[kind] = e.mustUpload("root-tok", id, "a", "", "x").GetId()
	}
	e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "root-tok", map[string]any{"memory": "disabled"})
	for kind, id := range docs {
		wantUpload, wantDelete := http.StatusConflict, http.StatusConflict
		if kind == domain.DocumentKindRole || kind == domain.DocumentKindOrgMemory { // not team-a's memory
			wantUpload, wantDelete = http.StatusCreated, http.StatusNoContent
		}
		path := "/v1/documents/" + id + "/attachments"
		if code, out := e.upload("root-tok", id, "b", "", "x", nil); code != wantUpload {
			t.Errorf("upload to %s = %d, want %d (%s)", kind, code, wantUpload, out)
		}
		e.expect(http.StatusOK, http.MethodGet, path+"/"+atts[kind], "root-tok", nil)
		e.expect(wantDelete, http.MethodDelete, path+"/"+atts[kind], "root-tok", nil)
	}
}

func TestREST_Attachments_BuiltinRole(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	if err := e.store.CreateRole(ctx, &domain.Role{ID: "rb", Name: "builtin", Builtin: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.store.CreateDocument(ctx, &domain.Document{ID: "doc_b", Kind: domain.DocumentKindRole, RoleID: "rb", Title: "T"}, domain.ActorNamed("ann")); err != nil {
		t.Fatal(err)
	}
	if code, out := e.upload("root-tok", "doc_b", "a", "", "x", nil); code != http.StatusConflict {
		t.Errorf("upload to a built-in role = %d (%s)", code, out)
	}
}

func TestMCP_Attachments(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	docs := attachmentDocs(t, e)
	e.grant(e.agentA.ID, "self", "memory:read", "memory:write")
	e.grant(e.agentA.ID, "*", "role:read")
	deps := MCPDeps{Store: guardMemoryWrites(e.store), Provisioning: NewProvisioningService(e.store, NewHealthService(), 10), Authz: e.authz}
	ctx := contextWithAgentID(hiveauth.ContextWithIdentity(context.Background(),
		hiveauth.Identity{Subject: e.agentA.ID, Username: e.agentA.ID, AuthMethod: "mtls"}), e.agentA.ID)
	list := attachmentTool(deps, false, listAttachmentsTool)
	get := attachmentTool(deps, false, getAttachmentTool)
	upload := attachmentTool(deps, true, uploadAttachmentTool)
	del := attachmentTool(deps, true, deleteAttachmentTool)
	mem := docs[domain.DocumentKindMemory]

	binary := "\x00\xff\x01"
	for _, c := range []struct{ encoding, content, data string }{
		{"", "héllo", "héllo"}, {"base64", base64.StdEncoding.EncodeToString([]byte(binary)), binary},
	} {
		var info attachmentInfoResponse
		args := map[string]any{"document_id": mem, "filename": "f", "content": c.content}
		if c.encoding != "" {
			args["encoding"] = c.encoding
		}
		unmarshalResult(t, callTool(t, upload, ctx, args), &info)
		if info.SizeBytes != int64(len(c.data)) || info.CreatedBy != e.agentA.ID {
			t.Errorf("uploaded = %+v", info)
		}
		var got attachmentContentResponse
		unmarshalResult(t, callTool(t, get, ctx, map[string]any{"document_id": mem, "attachment_id": info.ID}), &got)
		if got.Content != c.content || got.ID != info.ID || (got.Encoding == "base64") != (c.encoding == "base64") {
			t.Errorf("got = %+v", got)
		}
	}

	// get_memory shows the attachments; a document without any has no key.
	var doc memoryDocResponse
	unmarshalResult(t, callTool(t, makeGetMemory(deps), ctx, map[string]any{"id": mem}), &doc)
	if len(doc.Attachments) != 2 || doc.Attachments[0].Filename != "f" {
		t.Errorf("get_memory attachments = %+v", doc.Attachments)
	}
	if text := resultText(t, callTool(t, makeGetMemory(deps), ctx, map[string]any{"id": docs[domain.DocumentKindOrgMemory]})); strings.Contains(text, "attachments") {
		t.Errorf("get_memory without attachments = %s", text)
	}

	// Over 2 MiB the tool points to the CLI.
	big := &domain.DocumentAttachmentData{DocumentAttachment: domain.DocumentAttachment{ID: "att_big", DocumentID: mem, Filename: "big"}, Data: make([]byte, maxToolAttachmentBytes+1)}
	if err := e.store.CreateDocumentAttachment(context.Background(), big); err != nil {
		t.Fatal(err)
	}
	if text := errIf(t, callTool(t, get, ctx, map[string]any{"document_id": mem, "attachment_id": "att_big"})); !strings.Contains(text, "hive memory attachments get "+mem+" att_big") {
		t.Errorf("big file = %q", text)
	}

	if res := callTool(t, del, ctx, map[string]any{"document_id": mem, "attachment_id": "att_big"}); res.IsError {
		t.Errorf("delete = %s", resultText(t, res))
	}
	for what, res := range map[string]string{
		"get deleted":     errIf(t, callTool(t, get, ctx, map[string]any{"document_id": mem, "attachment_id": "att_big"})),
		"delete deleted":  errIf(t, callTool(t, del, ctx, map[string]any{"document_id": mem, "attachment_id": "att_big"})),
		"bad base64":      errIf(t, callTool(t, upload, ctx, map[string]any{"document_id": mem, "filename": "f", "content": "%", "encoding": "base64"})),
		"bad encoding":    errIf(t, callTool(t, upload, ctx, map[string]any{"document_id": mem, "filename": "f", "content": "x", "encoding": "hex"})),
		"empty":           errIf(t, callTool(t, upload, ctx, map[string]any{"document_id": mem, "filename": "f", "content": ""})),
		"org upload":      errIf(t, callTool(t, upload, ctx, map[string]any{"document_id": docs[domain.DocumentKindOrgMemory], "filename": "f", "content": "x"})),
		"role upload":     errIf(t, callTool(t, upload, ctx, map[string]any{"document_id": docs[domain.DocumentKindRole], "filename": "f", "content": "x"})),
		"unknown":         errIf(t, callTool(t, list, ctx, map[string]any{"document_id": "doc_none"})),
		"without the ID":  errIf(t, callTool(t, list, ctx, map[string]any{})),
		"over the server": errIf(t, callTool(t, attachmentTool(MCPDeps{Store: deps.Store, Authz: deps.Authz, MaxAttachmentBytes: 3}, true, uploadAttachmentTool), ctx, map[string]any{"document_id": mem, "filename": "f", "content": "four"})),
	} {
		if res == "" {
			t.Errorf("%s: no error", what)
		}
	}
	// Role documents are readable with role:read.
	if res := callTool(t, list, ctx, map[string]any{"document_id": docs[domain.DocumentKindRole]}); res.IsError {
		t.Errorf("list of a role document = %s", resultText(t, res))
	}

	team, err := e.store.GetTeam(context.Background(), e.teamA.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+team.ID, "root-tok", map[string]any{"memory": "disabled"})
	if text := errIf(t, callTool(t, upload, ctx, map[string]any{"document_id": mem, "filename": "f", "content": "x"})); !strings.Contains(text, "memory disabled") {
		t.Errorf("upload with memory off = %q", text)
	}
}
