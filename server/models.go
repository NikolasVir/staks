package main

import "strings"

var validStatuses = map[string]bool{
	"backlog":     true,
	"in_progress": true,
	"blocked":     true,
	"done":        true,
}

type Ticket struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Status      string          `json:"status"`
	Position    int             `json:"position"`
	Description string          `json:"description"`
	NeedsHuman  bool            `json:"needsHuman"`
	Author      string          `json:"author"`
	UpdatedAt   string          `json:"updatedAt"`
	CompletedAt *string         `json:"completedAt"`
	Comments    []TicketComment `json:"comments"`
}

type TicketSummary struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	Status       string  `json:"status"`
	Position     int     `json:"position"`
	NeedsHuman   bool    `json:"needsHuman"`
	Author       string  `json:"author"`
	UpdatedAt    string  `json:"updatedAt"`
	CompletedAt  *string `json:"completedAt"`
	CommentCount int     `json:"commentCount"`
}

type TicketComment struct {
	ID        int64  `json:"id"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

type WikiPage struct {
	ID           string   `json:"id"`
	CategoryPath []string `json:"categoryPath"`
	Title        string   `json:"title"`
	Content      string   `json:"content"`
	UpdatedAt    string   `json:"updatedAt"`
	UpdatedBy    string   `json:"updatedBy"`
}

type WikiSummary struct {
	ID           string   `json:"id"`
	CategoryPath []string `json:"categoryPath"`
	Title        string   `json:"title"`
	UpdatedAt    string   `json:"updatedAt"`
	UpdatedBy    string   `json:"updatedBy"`
}

type SearchHit struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Title string `json:"title"`
	Meta  string `json:"meta"`
}

type APIKey struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	Prefix     string  `json:"prefix"`
	CreatedAt  string  `json:"createdAt"`
	LastUsedAt *string `json:"lastUsedAt"`
}

type APIKeyCreated struct {
	APIKey
	Key string `json:"key"`
}

type AuthStatus struct {
	SetupRequired bool   `json:"setupRequired"`
	Authenticated bool   `json:"authenticated"`
	User          string `json:"user,omitempty"`
	ServerName    string `json:"serverName"`
}

type ServerSettings struct {
	ServerName string `json:"serverName"`
}

type patchSettingsReq struct {
	ServerName *string `json:"serverName"`
}

type createTicketReq struct {
	Title       string `json:"title"`
	Status      string `json:"status"`
	Description string `json:"description"`
	NeedsHuman  bool   `json:"needsHuman"`
}

type patchTicketReq struct {
	Title       *string `json:"title"`
	Status      *string `json:"status"`
	Position    *int    `json:"position"`
	Description *string `json:"description"`
	NeedsHuman  *bool   `json:"needsHuman"`
}

type createCommentReq struct {
	Body string `json:"body"`
}

type upsertWikiReq struct {
	ID           string   `json:"id,omitempty"`
	CategoryPath []string `json:"categoryPath"`
	Title        string   `json:"title"`
	Content      string   `json:"content"`
}

type setupReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginReq struct {
	Password string `json:"password"`
}

type createKeyReq struct {
	Name string `json:"name"`
}

type Attachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	MimeType    string `json:"mimeType"`
	SizeBytes   int64  `json:"sizeBytes"`
	SHA256      string `json:"sha256"`
	Description string `json:"description"`
	UploadedBy  string `json:"uploadedBy"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
	URL         string `json:"url"`
	Markdown    string `json:"markdown"`
}

type AttachmentWithContent struct {
	Attachment
	Encoding string `json:"encoding,omitempty"`
	Content  string `json:"content,omitempty"`
	Note     string `json:"note,omitempty"`
}

type uploadAttachmentJSONReq struct {
	Filename    string  `json:"filename"`
	Content     string  `json:"content"`
	Encoding    string  `json:"encoding,omitempty"`
	MimeType    string  `json:"mimeType,omitempty"`
	Description *string `json:"description,omitempty"`
}

type patchAttachmentReq struct {
	Filename    *string `json:"filename"`
	Description *string `json:"description"`
}

type createUploadURLReq struct {
	Filename    string  `json:"filename"`
	MimeType    string  `json:"mimeType,omitempty"`
	Description *string `json:"description,omitempty"`
	ReplaceID   string  `json:"replaceId,omitempty"`
}

type UploadURLResponse struct {
	UploadURL  string `json:"uploadUrl"`
	UploadPath string `json:"uploadPath"`
	Method     string `json:"method"`
	ExpiresAt  string `json:"expiresAt"`
	MaxBytes   int64  `json:"maxBytes"`
	Filename   string `json:"filename"`
	ReplaceID  string `json:"replaceId,omitempty"`
}

func normalizeCategoryPath(path []string) []string {
	out := make([]string, 0, len(path))
	for _, seg := range path {
		if s := strings.TrimSpace(seg); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"General"}
	}
	return out
}

func slugify(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		default:
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	res := strings.TrimRight(b.String(), "-")
	if res == "" {
		return "page"
	}
	return res
}
