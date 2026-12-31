package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

const mcpProtocolVersion = "2025-03-26"

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

var mcpTools = []mcpToolDef{
	{
		Name:        "list_board",
		Description: "List Kanban board tickets as compact summaries (id, title, status, needsHuman, author, completedAt, commentCount). By default excludes Done tickets older than 7 days; pass includeArchived=true for full history.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"status": map[string]any{
					"type":        "string",
					"enum":        []string{"backlog", "in_progress", "blocked", "done"},
					"description": "Optional column filter.",
				},
				"needsHuman": map[string]any{
					"type":        "boolean",
					"description": "Optional filter: true for tickets requiring human action, false for AI-ready tickets.",
				},
				"includeArchived": map[string]any{
					"type":        "boolean",
					"description": "Include Done tickets completed more than 7 days ago.",
				},
			},
		},
	},
	{
		Name:        "get_ticket",
		Description: "Fetch a single ticket with its full Markdown description and all comments.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id": map[string]any{"type": "string", "description": "Ticket ID, e.g. STK-1"},
			},
		},
	},
	{
		Name:        "create_ticket",
		Description: "Create a new Kanban ticket. Use [[wiki-slug]] or [[STK-N]] in description to link wiki pages and tickets.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"title"},
			"properties": map[string]any{
				"title":       map[string]any{"type": "string"},
				"status":      map[string]any{"type": "string", "enum": []string{"backlog", "in_progress", "blocked", "done"}},
				"description": map[string]any{"type": "string"},
				"needsHuman":  map[string]any{"type": "boolean", "description": "Set true when physical action, purchase, or human-only UI interaction is required."},
			},
		},
	},
	{
		Name:        "update_ticket",
		Description: "Update a ticket's title, status column, position, description, or needsHuman flag.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id":          map[string]any{"type": "string"},
				"title":       map[string]any{"type": "string"},
				"status":      map[string]any{"type": "string", "enum": []string{"backlog", "in_progress", "blocked", "done"}},
				"position":    map[string]any{"type": "integer"},
				"description": map[string]any{"type": "string"},
				"needsHuman":  map[string]any{"type": "boolean"},
			},
		},
	},
	{
		Name:        "add_comment",
		Description: "Append a progress update or handoff note to a ticket.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id", "body"},
			"properties": map[string]any{
				"id":   map[string]any{"type": "string"},
				"body": map[string]any{"type": "string"},
			},
		},
	},
	{
		Name:        "list_wiki",
		Description: "List all wiki pages as compact summaries (id/slug, title, categoryPath, updatedAt, updatedBy) without full content.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "get_wiki",
		Description: "Fetch a single wiki page with its full Markdown content.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"slug"},
			"properties": map[string]any{
				"slug": map[string]any{"type": "string"},
			},
		},
	},
	{
		Name:        "upsert_wiki",
		Description: "Create a new wiki page, or update an existing page if slug already exists. Use [[wiki-slug]] or [[STK-N]] for internal links.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"title", "content"},
			"properties": map[string]any{
				"slug":         map[string]any{"type": "string", "description": "Optional slug. If it matches an existing page, updates it; otherwise creates a page."},
				"title":        map[string]any{"type": "string"},
				"categoryPath": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"content":      map[string]any{"type": "string"},
			},
		},
	},
	{
		Name:        "search",
		Description: "Full-text FTS5 search across all wiki pages, tickets, and ticket comments.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"query"},
			"properties": map[string]any{
				"query": map[string]any{"type": "string"},
			},
		},
	},
	{
		Name:        "list_attachments",
		Description: "List uploaded file attachments (id, filename, mimeType, sizeBytes, description, url, markdown, uploadedBy, updatedAt). Optional query filters by filename, description, id, or MIME type.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Optional substring filter."},
			},
		},
	},
	{
		Name:        "get_attachment",
		Description: "Fetch attachment metadata by ID (e.g. ATT-1). Set includeContent=true to also read file content (returned as UTF-8 text for CSV/JSON/YAML/Markdown/logs/plain text up to 1 MiB, or base64 for binary files up to 512 KiB).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id":             map[string]any{"type": "string", "description": "Attachment ID, e.g. ATT-1"},
				"includeContent": map[string]any{"type": "boolean", "description": "Include file contents in the response."},
			},
		},
	},
	{
		Name:        "upload_attachment",
		Description: "Upload a new text or small file attachment inline (CSV, JSON, YAML, Markdown, logs, configs) and return its ID, URL, and ready-to-embed Markdown snippet. For binary or large files (photos, screenshots, PDFs), prefer create_upload_url instead of inline base64.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"filename", "content"},
			"properties": map[string]any{
				"filename":    map[string]any{"type": "string", "description": "Filename including extension, e.g. metrics.csv or notes.txt"},
				"content":     map[string]any{"type": "string", "description": "File content as UTF-8 text (default) or base64 when encoding='base64'."},
				"encoding":    map[string]any{"type": "string", "enum": []string{"utf8", "base64"}, "description": "Content encoding (defaults to utf8)."},
				"mimeType":    map[string]any{"type": "string", "description": "Optional MIME type override."},
				"description": map[string]any{"type": "string", "description": "Optional caption or alt text."},
			},
		},
	},
	{
		Name:        "create_upload_url",
		Description: "Mint a short-lived (120s), single-use, capability-scoped HTTP POST upload URL for binary or large files (photos, screenshots, PDFs, archives) without sending inline base64 or exposing Bearer API keys. Upload via curl (`curl -sS -X POST --data-binary @file <uploadUrl>` or `curl -sS -F file=@file <uploadUrl>`) or PowerShell (`Invoke-RestMethod -Method Post -InFile file -Uri <uploadUrl>`). Returns the created or replaced Attachment JSON on upload.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"filename"},
			"properties": map[string]any{
				"filename":    map[string]any{"type": "string", "description": "Filename including extension, e.g. label.jpg or report.pdf"},
				"mimeType":    map[string]any{"type": "string", "description": "Optional MIME type override."},
				"description": map[string]any{"type": "string", "description": "Optional caption or alt text."},
				"replaceId":   map[string]any{"type": "string", "description": "Optional existing attachment ID (e.g. ATT-1) to replace its file bytes while keeping the same ID and URLs."},
			},
		},
	},
	{
		Name:        "update_attachment",
		Description: "Edit an attachment's filename, description, and/or replace its file content while keeping the same ATT-N ID and Markdown URLs.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id":          map[string]any{"type": "string", "description": "Attachment ID, e.g. ATT-1"},
				"filename":    map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"content":     map[string]any{"type": "string", "description": "Optional replacement file content."},
				"encoding":    map[string]any{"type": "string", "enum": []string{"utf8", "base64"}, "description": "Encoding for replacement content (defaults to utf8)."},
				"mimeType":    map[string]any{"type": "string"},
			},
		},
	},
	{
		Name:        "delete_attachment",
		Description: "Permanently delete an attachment and its stored file by ID.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id": map[string]any{"type": "string", "description": "Attachment ID, e.g. ATT-1"},
			},
		},
	},
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	maxBody := s.uploadLimitBytes()*4/3 + (1 << 20)
	if maxBody < 4<<20 {
		maxBody = 4 << 20
	}
	var req rpcRequest
	if err := decodeJSONLimit(r, &req, maxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "invalid JSON-RPC request: " + err.Error()},
		})
		return
	}

	// JSON-RPC notifications have no id and expect 202 Accepted with empty body.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "staks", "version": appVersion},
			},
		})
	case "ping":
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	case "tools/list":
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": mcpTools},
		})
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
			})
			return
		}
		result, err := s.dispatchMCPTool(r.Context(), params.Name, params.Arguments, s.actorFromRequest(r), s.publicBaseURL(r))
		if err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]string{{"type": "text", "text": err.Error()}},
				},
			})
			return
		}
		encoded, _ := json.MarshalIndent(result, "", "  ")
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]string{{"type": "text", "text": string(encoded)}},
			},
		})
	default:
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		})
	}
}

func (s *Server) dispatchMCPTool(ctx context.Context, name string, rawArgs json.RawMessage, actor, baseURL string) (any, error) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}

	switch name {
	case "list_board":
		var a struct {
			Status          string `json:"status"`
			NeedsHuman      *bool  `json:"needsHuman"`
			IncludeArchived bool   `json:"includeArchived"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.listTicketSummaries(ctx, a.Status, !a.IncludeArchived, a.NeedsHuman)

	case "get_ticket":
		var a struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.getTicket(ctx, a.ID)

	case "create_ticket":
		var a createTicketReq
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.createTicket(ctx, a, actor)

	case "update_ticket":
		var a struct {
			ID          string  `json:"id"`
			Title       *string `json:"title"`
			Status      *string `json:"status"`
			Position    *int    `json:"position"`
			Description *string `json:"description"`
			NeedsHuman  *bool   `json:"needsHuman"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.patchTicket(ctx, a.ID, patchTicketReq{
			Title:       a.Title,
			Status:      a.Status,
			Position:    a.Position,
			Description: a.Description,
			NeedsHuman:  a.NeedsHuman,
		}, actor)

	case "add_comment":
		var a struct {
			ID   string `json:"id"`
			Body string `json:"body"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.addComment(ctx, a.ID, a.Body, actor)

	case "list_wiki":
		return s.listWikiSummaries(ctx)

	case "get_wiki":
		var a struct {
			Slug string `json:"slug"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.getWikiPage(ctx, a.Slug)

	case "upsert_wiki":
		var a struct {
			Slug         string   `json:"slug"`
			Title        string   `json:"title"`
			CategoryPath []string `json:"categoryPath"`
			Content      string   `json:"content"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		if a.Slug != "" {
			if _, err := s.getWikiPage(ctx, a.Slug); err == nil {
				return s.updateWikiPage(ctx, a.Slug, upsertWikiReq{
					Title:        a.Title,
					CategoryPath: a.CategoryPath,
					Content:      a.Content,
				}, actor)
			} else if !errors.Is(err, errNotFound) {
				return nil, err
			}
		}
		return s.createWikiPage(ctx, upsertWikiReq{
			ID:           a.Slug,
			Title:        a.Title,
			CategoryPath: a.CategoryPath,
			Content:      a.Content,
		}, actor)

	case "search":
		var a struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.searchAll(ctx, a.Query)

	case "list_attachments":
		var a struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.listAttachments(ctx, a.Query)

	case "get_attachment":
		var a struct {
			ID             string `json:"id"`
			IncludeContent bool   `json:"includeContent"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		if !a.IncludeContent {
			return s.getAttachment(ctx, a.ID)
		}
		att, data, err := s.readAttachmentBytes(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		out := AttachmentWithContent{Attachment: att}
		if isTextAttachment(att.MimeType, data) {
			if len(data) <= mcpMaxTextBytes {
				out.Encoding = "utf8"
				out.Content = string(data)
			} else {
				out.Note = fmt.Sprintf("text file exceeds %d KiB MCP inline limit; download via REST GET %s", mcpMaxTextBytes>>10, att.URL)
			}
		} else {
			if len(data) <= mcpMaxBinaryBytes {
				out.Encoding = "base64"
				out.Content = base64.StdEncoding.EncodeToString(data)
			} else {
				out.Note = fmt.Sprintf("binary file exceeds %d KiB MCP inline limit; download via REST GET %s", mcpMaxBinaryBytes>>10, att.URL)
			}
		}
		return out, nil

	case "upload_attachment":
		var a struct {
			Filename    string `json:"filename"`
			Content     string `json:"content"`
			Encoding    string `json:"encoding"`
			MimeType    string `json:"mimeType"`
			Description string `json:"description"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		data, err := decodeAttachmentContent(a.Content, a.Encoding)
		if err != nil {
			return nil, err
		}
		return s.createAttachment(ctx, a.Filename, a.MimeType, a.Description, data, actor)

	case "create_upload_url":
		var a createUploadURLReq
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.createUploadURL(ctx, a, actor, baseURL)

	case "update_attachment":
		var a struct {
			ID          string  `json:"id"`
			Filename    *string `json:"filename"`
			Description *string `json:"description"`
			Content     *string `json:"content"`
			Encoding    string  `json:"encoding"`
			MimeType    string  `json:"mimeType"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		if a.Content != nil {
			data, err := decodeAttachmentContent(*a.Content, a.Encoding)
			if err != nil {
				return nil, err
			}
			fname := ""
			if a.Filename != nil {
				fname = *a.Filename
			}
			return s.replaceAttachmentFile(ctx, a.ID, fname, a.MimeType, a.Description, data, actor)
		}
		return s.updateAttachmentMeta(ctx, a.ID, patchAttachmentReq{
			Filename:    a.Filename,
			Description: a.Description,
		}, actor)

	case "delete_attachment":
		var a struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		if err := s.deleteAttachment(ctx, a.ID); err != nil {
			return nil, err
		}
		return map[string]string{"deleted": a.ID}, nil

	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}
