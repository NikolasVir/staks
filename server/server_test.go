package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestServerWithDB(t *testing.T) (http.Handler, *http.Cookie, *sql.DB) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "staks.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	webDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<!doctype html><html>STAKS</html>"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}

	uploadsDir := filepath.Join(t.TempDir(), "uploads")
	store, err := newLocalAttachmentStore(uploadsDir)
	if err != nil {
		t.Fatalf("newLocalAttachmentStore: %v", err)
	}

	srv := &Server{
		db:             db,
		defaultUser:    "admin",
		webDir:         webDir,
		attachments:    store,
		uploadTokens:   newUploadTokenStore(uploadTokenTTL),
		maxUploadBytes: 2 << 20,
		logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	h := srv.routes()

	// Complete first-run setup and capture owner session cookie.
	rec := doReq(t, h, "POST", "/api/auth/setup", map[string]any{
		"username": "admin",
		"password": "test-password-123",
	}, nil, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup status = %d, body = %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie after setup")
	}
	return h, cookies[0], db
}

func newTestServer(t *testing.T) (http.Handler, *http.Cookie) {
	h, cookie, _ := newTestServerWithDB(t)
	return h, cookie
}

func doReq(t *testing.T, h http.Handler, method, target string, body any, cookie *http.Cookie, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAuthAndAPIKeys(t *testing.T) {
	h, cookie := newTestServer(t)

	// Health endpoint is public and exposes version metadata
	if rec := doReq(t, h, "GET", "/api/health", nil, nil, ""); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"version"`)) {
		t.Fatalf("GET /api/health failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Unauthenticated API & MCP calls fail with 401
	if rec := doReq(t, h, "GET", "/api/tickets", nil, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/tickets, got %d", rec.Code)
	}
	if rec := doReq(t, h, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /mcp, got %d", rec.Code)
	}

	// Owner creates an API key for an agent
	keyRec := doReq(t, h, "POST", "/api/keys", map[string]any{"name": "agent-a"}, cookie, "")
	if keyRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/keys status = %d, body = %s", keyRec.Code, keyRec.Body.String())
	}
	var createdKey APIKeyCreated
	_ = json.Unmarshal(keyRec.Body.Bytes(), &createdKey)
	if createdKey.Key == "" || createdKey.Name != "agent-a" {
		t.Fatalf("unexpected api key response: %+v", createdKey)
	}

	// Agent cannot manage keys (403 Forbidden)
	if rec := doReq(t, h, "GET", "/api/keys", nil, nil, createdKey.Key); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent GET /api/keys, got %d", rec.Code)
	}

	// Agent creates a ticket and gets attributed as agent-a
	tRec := doReq(t, h, "POST", "/api/tickets", map[string]any{
		"title":  "Agent created task",
		"status": "backlog",
	}, nil, createdKey.Key)
	if tRec.Code != http.StatusCreated {
		t.Fatalf("agent POST /api/tickets status = %d", tRec.Code)
	}
	var ticket Ticket
	_ = json.Unmarshal(tRec.Body.Bytes(), &ticket)
	if ticket.Author != "agent-a" {
		t.Fatalf("expected author=agent-a, got %q", ticket.Author)
	}

	// Revoking key immediately blocks subsequent calls
	delRec := doReq(t, h, "DELETE", "/api/keys/1", nil, cookie, "")
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/keys/1 status = %d", delRec.Code)
	}
	if rec := doReq(t, h, "GET", "/api/tickets", nil, nil, createdKey.Key); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after key revoke, got %d", rec.Code)
	}

	// Login with wrong password fails, right password succeeds
	if rec := doReq(t, h, "POST", "/api/auth/login", map[string]any{"password": "wrong"}, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad password, got %d", rec.Code)
	}
	if rec := doReq(t, h, "POST", "/api/auth/login", map[string]any{"password": "test-password-123"}, nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid login, got %d", rec.Code)
	}
}

func TestWikiTicketsSearchAndExport(t *testing.T) {
	h, cookie := newTestServer(t)

	// Create wiki page
	rec := doReq(t, h, "POST", "/api/wiki", map[string]any{
		"categoryPath": []string{"Infrastructure", "Servers"},
		"title":        "Server Baseline",
		"content":      "## Hardware\nLinux server on 10.0.0.10 with rootless Podman.",
	}, cookie, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/wiki status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var created WikiPage
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ID != "server-baseline" {
		t.Fatalf("unexpected slug: %q", created.ID)
	}

	// Summary mode omits full content
	sumRec := doReq(t, h, "GET", "/api/wiki?summary=1", nil, cookie, "")
	if sumRec.Code != http.StatusOK || bytes.Contains(sumRec.Body.Bytes(), []byte("rootless Podman")) {
		t.Fatalf("summary wiki leaked content or failed: status=%d body=%s", sumRec.Code, sumRec.Body.String())
	}

	// Create ticket, move it, comment on it
	tRec := doReq(t, h, "POST", "/api/tickets", map[string]any{
		"title":       "Configure UPS NUT",
		"status":      "backlog",
		"description": "See [[server-baseline]]",
	}, cookie, "")
	if tRec.Code != http.StatusCreated {
		t.Fatalf("POST ticket status = %d", tRec.Code)
	}
	if rec := doReq(t, h, "PATCH", "/api/tickets/STK-1", map[string]any{"status": "in_progress", "position": 0}, cookie, ""); rec.Code != http.StatusOK {
		t.Fatalf("PATCH ticket status = %d", rec.Code)
	}
	if rec := doReq(t, h, "POST", "/api/tickets/STK-1/comments", map[string]any{"body": "USB HID cyberpower ok"}, cookie, ""); rec.Code != http.StatusCreated {
		t.Fatalf("POST comment status = %d", rec.Code)
	}

	// FTS5 search finds comment text
	sRec := doReq(t, h, "GET", "/api/search?q=cyberpower", nil, cookie, "")
	var hits []SearchHit
	_ = json.Unmarshal(sRec.Body.Bytes(), &hits)
	if len(hits) != 1 || hits[0].ID != "STK-1" {
		t.Fatalf("unexpected search hits: %+v", hits)
	}

	// Export returns valid zip with both wiki and ticket markdown files
	expRec := doReq(t, h, "GET", "/api/export", nil, cookie, "")
	if expRec.Code != http.StatusOK {
		t.Fatalf("GET /api/export status = %d", expRec.Code)
	}
	zr, err := zip.NewReader(bytes.NewReader(expRec.Body.Bytes()), int64(expRec.Body.Len()))
	if err != nil {
		t.Fatalf("invalid zip export: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("expected 2 files in zip export, got %d", len(zr.File))
	}

	// SPA deep link stays public, unknown /api returns 404
	if spa := doReq(t, h, "GET", "/wiki/some-page", nil, nil, ""); spa.Code != http.StatusOK {
		t.Fatalf("expected 200 for SPA route, got %d", spa.Code)
	}
	if nf := doReq(t, h, "GET", "/api/does-not-exist", nil, cookie, ""); nf.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /api route, got %d", nf.Code)
	}
}

func TestMCPEndpoint(t *testing.T) {
	h, cookie := newTestServer(t)

	// Create Bearer key for an MCP agent
	keyRec := doReq(t, h, "POST", "/api/keys", map[string]any{"name": "mcp-bot"}, cookie, "")
	var createdKey APIKeyCreated
	_ = json.Unmarshal(keyRec.Body.Bytes(), &createdKey)

	// initialize
	initRec := doReq(t, h, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
	}, nil, createdKey.Key)
	if initRec.Code != http.StatusOK || !bytes.Contains(initRec.Body.Bytes(), []byte(mcpProtocolVersion)) {
		t.Fatalf("MCP initialize failed: status=%d body=%s", initRec.Code, initRec.Body.String())
	}

	// tools/list
	listRec := doReq(t, h, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	}, nil, createdKey.Key)
	if listRec.Code != http.StatusOK || !bytes.Contains(listRec.Body.Bytes(), []byte("upsert_wiki")) {
		t.Fatalf("MCP tools/list failed: %s", listRec.Body.String())
	}

	// tools/call upsert_wiki as mcp-bot
	callRec := doReq(t, h, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "upsert_wiki",
			"arguments": map[string]any{
				"slug":         "voice-notes",
				"title":        "Voice Notes",
				"categoryPath": []string{"Docs", "Automation"},
				"content":      "TTS latency benchmark.",
			},
		},
	}, nil, createdKey.Key)
	if callRec.Code != http.StatusOK || !bytes.Contains(callRec.Body.Bytes(), []byte(`\"updatedBy\": \"mcp-bot\"`)) {
		t.Fatalf("MCP upsert_wiki failed: %s", callRec.Body.String())
	}

	// tools/call list_wiki returns compact summary without content body
	wikiListRec := doReq(t, h, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_wiki", "arguments": map[string]any{}},
	}, nil, createdKey.Key)
	if wikiListRec.Code != http.StatusOK || bytes.Contains(wikiListRec.Body.Bytes(), []byte("TTS latency")) {
		t.Fatalf("MCP list_wiki should omit body content: %s", wikiListRec.Body.String())
	}
}

func TestDoneRetentionAndArchive(t *testing.T) {
	h, cookie, db := newTestServerWithDB(t)

	// Create backlog ticket -> completedAt is nil
	rec := doReq(t, h, "POST", "/api/tickets", map[string]any{"title": "Old task", "status": "backlog"}, cookie, "")
	var t1 Ticket
	_ = json.Unmarshal(rec.Body.Bytes(), &t1)
	if t1.CompletedAt != nil {
		t.Fatalf("expected nil completedAt for backlog ticket, got %v", *t1.CompletedAt)
	}

	// Move to done -> completedAt is set
	doneRec := doReq(t, h, "PATCH", "/api/tickets/STK-1", map[string]any{"status": "done"}, cookie, "")
	_ = json.Unmarshal(doneRec.Body.Bytes(), &t1)
	if t1.CompletedAt == nil {
		t.Fatalf("expected completedAt when moved to done")
	}

	// Backdate completed_at to 8 days ago -> hidden from ?active=1, still present in full history & GET /api/tickets/STK-1
	oldTS := time.Now().UTC().Add(-8 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := db.Exec(`UPDATE tickets SET completed_at = ? WHERE id = 'STK-1'`, oldTS); err != nil {
		t.Fatalf("backdate completed_at: %v", err)
	}

	activeRec := doReq(t, h, "GET", "/api/tickets?active=1", nil, cookie, "")
	var active []Ticket
	_ = json.Unmarshal(activeRec.Body.Bytes(), &active)
	if len(active) != 0 {
		t.Fatalf("expected 0 active tickets after 8d done, got %d", len(active))
	}

	allRec := doReq(t, h, "GET", "/api/tickets", nil, cookie, "")
	var all []Ticket
	_ = json.Unmarshal(allRec.Body.Bytes(), &all)
	if len(all) != 1 || all[0].ID != "STK-1" {
		t.Fatalf("expected archived ticket preserved in full list, got %+v", all)
	}

	if single := doReq(t, h, "GET", "/api/tickets/STK-1", nil, cookie, ""); single.Code != http.StatusOK {
		t.Fatalf("expected permalink GET /api/tickets/STK-1 to return 200, got %d", single.Code)
	}

	// Reopening clears completedAt and returns it to active board
	reopenRec := doReq(t, h, "PATCH", "/api/tickets/STK-1", map[string]any{"status": "in_progress"}, cookie, "")
	_ = json.Unmarshal(reopenRec.Body.Bytes(), &t1)
	if t1.CompletedAt != nil {
		t.Fatalf("expected nil completedAt after reopening, got %v", *t1.CompletedAt)
	}
}

func TestNeedsHumanFlagAndFilters(t *testing.T) {
	h, cookie := newTestServer(t)

	// Default needsHuman is false; explicit true is persisted
	r1 := doReq(t, h, "POST", "/api/tickets", map[string]any{"title": "AI script task"}, cookie, "")
	var t1 Ticket
	_ = json.Unmarshal(r1.Body.Bytes(), &t1)
	if t1.NeedsHuman {
		t.Fatalf("expected default needsHuman=false")
	}

	r2 := doReq(t, h, "POST", "/api/tickets", map[string]any{"title": "Swap CMOS battery", "needsHuman": true}, cookie, "")
	var t2 Ticket
	_ = json.Unmarshal(r2.Body.Bytes(), &t2)
	if !t2.NeedsHuman {
		t.Fatalf("expected needsHuman=true on created ticket")
	}

	// REST filter
	humanRec := doReq(t, h, "GET", "/api/tickets?needsHuman=true", nil, cookie, "")
	var humanList []Ticket
	_ = json.Unmarshal(humanRec.Body.Bytes(), &humanList)
	if len(humanList) != 1 || humanList[0].ID != t2.ID {
		t.Fatalf("expected only %s for needsHuman=true, got %+v", t2.ID, humanList)
	}

	aiRec := doReq(t, h, "GET", "/api/tickets?needsHuman=false", nil, cookie, "")
	var aiList []Ticket
	_ = json.Unmarshal(aiRec.Body.Bytes(), &aiList)
	if len(aiList) != 1 || aiList[0].ID != t1.ID {
		t.Fatalf("expected only %s for needsHuman=false, got %+v", t1.ID, aiList)
	}

	// PATCH toggle
	patchRec := doReq(t, h, "PATCH", "/api/tickets/"+t1.ID, map[string]any{"needsHuman": true}, cookie, "")
	_ = json.Unmarshal(patchRec.Body.Bytes(), &t1)
	if !t1.NeedsHuman {
		t.Fatalf("expected needsHuman=true after PATCH")
	}

	// MCP list_board filter
	keyRec := doReq(t, h, "POST", "/api/keys", map[string]any{"name": "mcp-bot"}, cookie, "")
	var key APIKeyCreated
	_ = json.Unmarshal(keyRec.Body.Bytes(), &key)

	mcpRec := doReq(t, h, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_board",
			"arguments": map[string]any{"needsHuman": false},
		},
	}, nil, key.Key)
	if mcpRec.Code != http.StatusOK || !bytes.Contains(mcpRec.Body.Bytes(), []byte(`"text":"[]"`)) {
		t.Fatalf("expected empty AI-ready list via MCP, got %s", mcpRec.Body.String())
	}

	// Same-column position-only reorder preserves author and updatedAt
	r3 := doReq(t, h, "POST", "/api/tickets", map[string]any{"title": "Created by bot", "status": "backlog"}, nil, key.Key)
	var t3 Ticket
	_ = json.Unmarshal(r3.Body.Bytes(), &t3)
	origAuthor, origUpdated := t3.Author, t3.UpdatedAt

	reorderRec := doReq(t, h, "PATCH", "/api/tickets/"+t3.ID, map[string]any{"status": "backlog", "position": 1}, cookie, "")
	var reordered Ticket
	_ = json.Unmarshal(reorderRec.Body.Bytes(), &reordered)
	if reordered.Author != origAuthor || reordered.UpdatedAt != origUpdated {
		t.Fatalf("expected reorder to preserve author/updatedAt (%s, %s), got (%s, %s)", origAuthor, origUpdated, reordered.Author, reordered.UpdatedAt)
	}
}

func TestAttachmentsCRUDAndMCP(t *testing.T) {
	h, cookie := newTestServer(t)

	// 1. Multipart upload of a CSV file
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, err := mw.CreateFormFile("file", "metrics.csv")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	csvBody := "host,temp_c\ntakos,42\nnpc,51\n"
	_, _ = fw.Write([]byte(csvBody))
	_ = mw.WriteField("description", "Daily temperatures")
	_ = mw.Close()

	upReq := httptest.NewRequest("POST", "/api/attachments", &mp)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.AddCookie(cookie)
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("multipart upload failed: status=%d body=%s", upRec.Code, upRec.Body.String())
	}
	var csvAtt Attachment
	_ = json.Unmarshal(upRec.Body.Bytes(), &csvAtt)
	if csvAtt.ID != "ATT-1" || csvAtt.MimeType != "text/csv" || csvAtt.Filename != "metrics.csv" || csvAtt.Description != "Daily temperatures" {
		t.Fatalf("unexpected csv attachment: %+v", csvAtt)
	}
	if csvAtt.Markdown != "[metrics.csv](/api/attachments/ATT-1/file)" {
		t.Fatalf("unexpected markdown snippet: %q", csvAtt.Markdown)
	}

	// 2. Download + ETag 304 + forced download
	fileRec := doReq(t, h, "GET", "/api/attachments/ATT-1/file", nil, cookie, "")
	if fileRec.Code != http.StatusOK || fileRec.Body.String() != csvBody {
		t.Fatalf("GET file failed: status=%d body=%q", fileRec.Code, fileRec.Body.String())
	}
	if fileRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	etag := fileRec.Header().Get("ETag")
	req304 := httptest.NewRequest("GET", "/api/attachments/ATT-1/file", nil)
	req304.AddCookie(cookie)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 with matching ETag, got %d", rec304.Code)
	}

	// 3. XSS safety: uploaded HTML/SVG must force Content-Disposition: attachment
	xssRec := doReq(t, h, "POST", "/api/attachments", map[string]any{
		"filename": "poc.svg",
		"content":  "<svg onload=alert(1)/>",
	}, cookie, "")
	if xssRec.Code != http.StatusCreated {
		t.Fatalf("svg upload failed: %d %s", xssRec.Code, xssRec.Body.String())
	}
	svgFile := doReq(t, h, "GET", "/api/attachments/ATT-2/file", nil, cookie, "")
	if !strings.HasPrefix(svgFile.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("expected attachment disposition for SVG, got %q", svgFile.Header().Get("Content-Disposition"))
	}

	// 4. PATCH metadata (rename & update description)
	patchRec := doReq(t, h, "PATCH", "/api/attachments/ATT-1", map[string]any{
		"filename":    "temps.csv",
		"description": "Updated temps",
	}, cookie, "")
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH attachment failed: %d %s", patchRec.Code, patchRec.Body.String())
	}
	_ = json.Unmarshal(patchRec.Body.Bytes(), &csvAtt)
	if csvAtt.Filename != "temps.csv" || csvAtt.Description != "Updated temps" {
		t.Fatalf("PATCH did not persist: %+v", csvAtt)
	}

	// 5. PUT replace file content keeps ID and updates SHA256
	oldHash := csvAtt.SHA256
	repRec := doReq(t, h, "PUT", "/api/attachments/ATT-1/file", map[string]any{
		"content": "host,temp_c\ntakos,39\n",
	}, cookie, "")
	if repRec.Code != http.StatusOK {
		t.Fatalf("PUT replace failed: %d %s", repRec.Code, repRec.Body.String())
	}
	_ = json.Unmarshal(repRec.Body.Bytes(), &csvAtt)
	if csvAtt.ID != "ATT-1" || csvAtt.SHA256 == oldHash {
		t.Fatalf("expected same ID and updated hash after replace: %+v", csvAtt)
	}

	// 6. Export zip includes attachments/
	expRec := doReq(t, h, "GET", "/api/export", nil, cookie, "")
	zr, err := zip.NewReader(bytes.NewReader(expRec.Body.Bytes()), int64(expRec.Body.Len()))
	if err != nil {
		t.Fatalf("invalid zip: %v", err)
	}
	foundAtt := false
	for _, f := range zr.File {
		if f.Name == "attachments/ATT-1-temps.csv" {
			foundAtt = true
		}
	}
	if !foundAtt {
		t.Fatalf("expected attachments/ATT-1-temps.csv in zip export")
	}

	// 7. MCP full CRUD (upload UTF-8 CSV + binary base64 PNG, list, get content, update, delete)
	keyRec := doReq(t, h, "POST", "/api/keys", map[string]any{"name": "att-bot"}, cookie, "")
	var key APIKeyCreated
	_ = json.Unmarshal(keyRec.Body.Bytes(), &key)

	callMCP := func(id int, tool string, args map[string]any) map[string]any {
		t.Helper()
		rec := doReq(t, h, "POST", "/mcp", map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params":  map[string]any{"name": tool, "arguments": args},
		}, nil, key.Key)
		if rec.Code != http.StatusOK {
			t.Fatalf("MCP %s HTTP %d: %s", tool, rec.Code, rec.Body.String())
		}
		var resp struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Result.IsError || len(resp.Result.Content) == 0 {
			t.Fatalf("MCP %s error: %s", tool, rec.Body.String())
		}
		var parsed map[string]any
		_ = json.Unmarshal([]byte(resp.Result.Content[0].Text), &parsed)
		return parsed
	}

	// Upload binary PNG via base64
	tinyPNG := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	upPNG := callMCP(1, "upload_attachment", map[string]any{
		"filename":    "shot.png",
		"content":     base64.StdEncoding.EncodeToString(tinyPNG),
		"encoding":    "base64",
		"description": "Board shot",
	})
	if upPNG["id"] != "ATT-3" || upPNG["markdown"] != "![Board shot](/api/attachments/ATT-3/file)" {
		t.Fatalf("unexpected MCP PNG upload: %+v", upPNG)
	}

	// Get CSV text content via MCP
	gotCSV := callMCP(2, "get_attachment", map[string]any{"id": "ATT-1", "includeContent": true})
	if gotCSV["encoding"] != "utf8" || gotCSV["content"] != "host,temp_c\ntakos,39\n" {
		t.Fatalf("unexpected MCP CSV get_attachment: %+v", gotCSV)
	}

	// Get PNG binary content via MCP
	gotPNG := callMCP(3, "get_attachment", map[string]any{"id": "ATT-3", "includeContent": true})
	if gotPNG["encoding"] != "base64" || gotPNG["content"] != base64.StdEncoding.EncodeToString(tinyPNG) {
		t.Fatalf("unexpected MCP PNG get_attachment: %+v", gotPNG)
	}

	// Update CSV content + description via MCP
	updCSV := callMCP(4, "update_attachment", map[string]any{
		"id":          "ATT-1",
		"description": "Bot updated",
		"content":     "host,temp_c\ntakos,38\n",
	})
	if updCSV["description"] != "Bot updated" || updCSV["uploadedBy"] != "att-bot" {
		t.Fatalf("unexpected MCP update_attachment: %+v", updCSV)
	}

	// Delete via MCP and confirm 404 via REST
	delRes := callMCP(5, "delete_attachment", map[string]any{"id": "ATT-3"})
	if delRes["deleted"] != "ATT-3" {
		t.Fatalf("unexpected MCP delete_attachment: %+v", delRes)
	}
	if gone := doReq(t, h, "GET", "/api/attachments/ATT-3", nil, cookie, ""); gone.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", gone.Code)
	}
}

func TestUploadURLTokenAndMCP(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "staks.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := newLocalAttachmentStore(filepath.Join(t.TempDir(), "uploads"))
	if err != nil {
		t.Fatalf("newLocalAttachmentStore: %v", err)
	}
	tokens := newUploadTokenStore(60 * time.Second)
	fakeNow := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	tokens.now = func() time.Time { return fakeNow }

	srv := &Server{
		db:             db,
		defaultUser:    "admin",
		attachments:    store,
		uploadTokens:   tokens,
		maxUploadBytes: 1024, // 1 KiB limit for size-cap test
		logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	h := srv.routes()

	// Setup owner & mint agent API key
	setupRec := doReq(t, h, "POST", "/api/auth/setup", map[string]any{
		"username": "admin",
		"password": "test-password-123",
	}, nil, "")
	cookie := setupRec.Result().Cookies()[0]
	keyRec := doReq(t, h, "POST", "/api/keys", map[string]any{"name": "upload-bot"}, cookie, "")
	var key APIKeyCreated
	_ = json.Unmarshal(keyRec.Body.Bytes(), &key)

	// 1. Mint upload URL via MCP with X-Forwarded headers
	mcpBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "create_upload_url",
			"arguments": map[string]any{
				"filename":    "serial-label.jpg",
				"description": "Drive serial label",
			},
		},
	})
	mcpReq := httptest.NewRequest("POST", "http://127.0.0.1:8083/mcp", bytes.NewReader(mcpBody))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set("Authorization", "Bearer "+key.Key)
	mcpReq.Header.Set("X-Forwarded-Proto", "https")
	mcpReq.Header.Set("X-Forwarded-Host", "staks.example.com")
	mcpRec := httptest.NewRecorder()
	h.ServeHTTP(mcpRec, mcpReq)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("MCP create_upload_url status=%d body=%s", mcpRec.Code, mcpRec.Body.String())
	}
	var rpcResp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	_ = json.Unmarshal(mcpRec.Body.Bytes(), &rpcResp)
	if rpcResp.Result.IsError {
		t.Fatalf("MCP create_upload_url returned error: %s", mcpRec.Body.String())
	}
	var minted UploadURLResponse
	_ = json.Unmarshal([]byte(rpcResp.Result.Content[0].Text), &minted)
	if !strings.HasPrefix(minted.UploadURL, "https://staks.example.com/api/attachments/upload/") {
		t.Fatalf("unexpected uploadUrl: %q", minted.UploadURL)
	}
	if minted.Method != "POST" || minted.MaxBytes != 1024 {
		t.Fatalf("unexpected UploadURLResponse: %+v", minted)
	}

	// 2. Upload raw JPEG bytes to the one-time URL WITHOUT any cookie or Bearer header
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	rawReq := httptest.NewRequest("POST", minted.UploadPath, bytes.NewReader(jpegBytes))
	rawReq.Header.Set("Content-Type", "application/octet-stream")
	rawRec := httptest.NewRecorder()
	h.ServeHTTP(rawRec, rawReq)
	if rawRec.Code != http.StatusCreated {
		t.Fatalf("raw token upload failed: status=%d body=%s", rawRec.Code, rawRec.Body.String())
	}
	var att Attachment
	_ = json.Unmarshal(rawRec.Body.Bytes(), &att)
	if att.ID != "ATT-1" || att.Filename != "serial-label.jpg" || att.MimeType != "image/jpeg" || att.UploadedBy != "upload-bot" {
		t.Fatalf("unexpected uploaded attachment: %+v", att)
	}
	if att.Markdown != "![Drive serial label](/api/attachments/ATT-1/file)" {
		t.Fatalf("unexpected markdown: %q", att.Markdown)
	}

	// Verify stored bytes match
	gotFile := doReq(t, h, "GET", "/api/attachments/ATT-1/file", nil, cookie, "")
	if gotFile.Code != http.StatusOK || !bytes.Equal(gotFile.Body.Bytes(), jpegBytes) {
		t.Fatalf("downloaded bytes mismatch: status=%d len=%d", gotFile.Code, gotFile.Body.Len())
	}

	// 3. Replaying the same single-use token MUST fail with 401
	replayReq := httptest.NewRequest("POST", minted.UploadPath, bytes.NewReader(jpegBytes))
	replayRec := httptest.NewRecorder()
	h.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on token replay, got %d", replayRec.Code)
	}

	// 4. Multipart upload + replaceId via REST POST /api/attachments/upload-urls
	repMintRec := doReq(t, h, "POST", "/api/attachments/upload-urls", map[string]any{
		"filename":  "serial-label-v2.jpg",
		"replaceId": "ATT-1",
	}, nil, key.Key)
	if repMintRec.Code != http.StatusCreated {
		t.Fatalf("REST create upload URL failed: %d %s", repMintRec.Code, repMintRec.Body.String())
	}
	var repMinted UploadURLResponse
	_ = json.Unmarshal(repMintRec.Body.Bytes(), &repMinted)

	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, _ := mw.CreateFormFile("file", "ignored.jpg")
	jpegV2 := append(append([]byte{}, jpegBytes...), 0xFF, 0xD9)
	_, _ = fw.Write(jpegV2)
	_ = mw.Close()

	mpReq := httptest.NewRequest("POST", repMinted.UploadPath, &mp)
	mpReq.Header.Set("Content-Type", mw.FormDataContentType())
	mpRec := httptest.NewRecorder()
	h.ServeHTTP(mpRec, mpReq)
	if mpRec.Code != http.StatusOK {
		t.Fatalf("multipart replace token upload failed: %d %s", mpRec.Code, mpRec.Body.String())
	}
	var replaced Attachment
	_ = json.Unmarshal(mpRec.Body.Bytes(), &replaced)
	if replaced.ID != "ATT-1" || replaced.Filename != "serial-label-v2.jpg" || replaced.SHA256 == att.SHA256 {
		t.Fatalf("unexpected replaced attachment: %+v", replaced)
	}

	// 5. Invalid replaceId fails fast with 404 at mint time
	badMint := doReq(t, h, "POST", "/api/attachments/upload-urls", map[string]any{
		"filename":  "x.bin",
		"replaceId": "ATT-999",
	}, cookie, "")
	if badMint.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for invalid replaceId, got %d", badMint.Code)
	}

	// 6. Expired token fails with 401
	expMintRec := doReq(t, h, "POST", "/api/attachments/upload-urls", map[string]any{
		"filename": "late.bin",
	}, cookie, "")
	var expMinted UploadURLResponse
	_ = json.Unmarshal(expMintRec.Body.Bytes(), &expMinted)
	fakeNow = fakeNow.Add(61 * time.Second)
	expReq := httptest.NewRequest("POST", expMinted.UploadPath, bytes.NewReader([]byte("hello")))
	expRec := httptest.NewRecorder()
	h.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired token, got %d", expRec.Code)
	}

	// 7. Oversized upload fails with 413
	bigMintRec := doReq(t, h, "POST", "/api/attachments/upload-urls", map[string]any{
		"filename": "too-big.bin",
	}, cookie, "")
	var bigMinted UploadURLResponse
	_ = json.Unmarshal(bigMintRec.Body.Bytes(), &bigMinted)
	bigReq := httptest.NewRequest("POST", bigMinted.UploadPath, bytes.NewReader(bytes.Repeat([]byte("A"), 2048)))
	bigRec := httptest.NewRecorder()
	h.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized upload, got %d body=%s", bigRec.Code, bigRec.Body.String())
	}
}

func TestServerNameSettings(t *testing.T) {
	h, cookie := newTestServer(t)

	// Default serverName is STAKS in /api/auth/status and /api/settings
	stRec := doReq(t, h, "GET", "/api/auth/status", nil, nil, "")
	var st AuthStatus
	_ = json.Unmarshal(stRec.Body.Bytes(), &st)
	if st.ServerName != "STAKS" {
		t.Fatalf("expected default serverName=STAKS, got %q", st.ServerName)
	}

	// Owner updates serverName
	updRec := doReq(t, h, "PATCH", "/api/settings", map[string]any{"serverName": "takos"}, cookie, "")
	if updRec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/settings status=%d body=%s", updRec.Code, updRec.Body.String())
	}
	var cfg ServerSettings
	_ = json.Unmarshal(updRec.Body.Bytes(), &cfg)
	if cfg.ServerName != "takos" {
		t.Fatalf("expected serverName=takos, got %q", cfg.ServerName)
	}

	// Reflected in /api/auth/status even when unauthenticated (for login screen)
	stRec = doReq(t, h, "GET", "/api/auth/status", nil, nil, "")
	_ = json.Unmarshal(stRec.Body.Bytes(), &st)
	if st.ServerName != "takos" {
		t.Fatalf("expected persisted serverName=takos, got %q", st.ServerName)
	}

	// Agent key cannot PATCH /api/settings (403)
	keyRec := doReq(t, h, "POST", "/api/keys", map[string]any{"name": "bot"}, cookie, "")
	var key APIKeyCreated
	_ = json.Unmarshal(keyRec.Body.Bytes(), &key)
	if forbidden := doReq(t, h, "PATCH", "/api/settings", map[string]any{"serverName": "nope"}, nil, key.Key); forbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent PATCH /api/settings, got %d", forbidden.Code)
	}

	// Blank string resets to default STAKS
	resetRec := doReq(t, h, "PATCH", "/api/settings", map[string]any{"serverName": "   "}, cookie, "")
	_ = json.Unmarshal(resetRec.Body.Bytes(), &cfg)
	if cfg.ServerName != "STAKS" {
		t.Fatalf("expected reset serverName=STAKS, got %q", cfg.ServerName)
	}
}
