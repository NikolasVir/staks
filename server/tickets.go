package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const doneBoardRetention = 7 * 24 * time.Hour

func isTicketArchived(t Ticket, now time.Time) bool {
	if t.Status != "done" {
		return false
	}
	raw := t.UpdatedAt
	if t.CompletedAt != nil && *t.CompletedAt != "" {
		raw = *t.CompletedAt
	}
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return false
	}
	return now.Sub(ts) > doneBoardRetention
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func parseOptionalBool(raw string) (*bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return nil, nil
	case "1", "true", "yes":
		v := true
		return &v, nil
	case "0", "false", "no":
		v := false
		return &v, nil
	default:
		return nil, fmt.Errorf("%w: invalid boolean %q", errBadRequest, raw)
	}
}

func (s *Server) listTickets(ctx context.Context, statusFilter string, activeOnly bool, needsHumanFilter *bool) ([]Ticket, error) {
	if statusFilter != "" && !validStatuses[statusFilter] {
		return nil, fmt.Errorf("%w: invalid status %q (use backlog, in_progress, blocked, done)", errBadRequest, statusFilter)
	}

	var rows *sql.Rows
	var err error
	if statusFilter != "" {
		rows, err = s.db.QueryContext(
			ctx,
			`SELECT id, title, status, position, description, needs_human, author, updated_at, completed_at
			 FROM tickets
			 WHERE status = ?
			 ORDER BY position ASC, updated_at DESC`,
			statusFilter,
		)
	} else {
		rows, err = s.db.QueryContext(
			ctx,
			`SELECT id, title, status, position, description, needs_human, author, updated_at, completed_at
			 FROM tickets
			 ORDER BY status ASC, position ASC, updated_at DESC`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	now := time.Now().UTC()
	tickets := make([]Ticket, 0)
	byID := make(map[string]int)
	for rows.Next() {
		var t Ticket
		var needsHuman int
		var completedAt sql.NullString
		if err := rows.Scan(&t.ID, &t.Title, &t.Status, &t.Position, &t.Description, &needsHuman, &t.Author, &t.UpdatedAt, &completedAt); err != nil {
			return nil, err
		}
		t.NeedsHuman = needsHuman != 0
		if completedAt.Valid && completedAt.String != "" {
			v := completedAt.String
			t.CompletedAt = &v
		}
		if activeOnly && isTicketArchived(t, now) {
			continue
		}
		if needsHumanFilter != nil && t.NeedsHuman != *needsHumanFilter {
			continue
		}
		t.Comments = make([]TicketComment, 0)
		byID[t.ID] = len(tickets)
		tickets = append(tickets, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	cRows, err := s.db.QueryContext(
		ctx,
		`SELECT id, ticket_id, author, body, created_at
		 FROM ticket_comments
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer cRows.Close()

	for cRows.Next() {
		var c TicketComment
		var ticketID string
		if err := cRows.Scan(&c.ID, &ticketID, &c.Author, &c.Body, &c.CreatedAt); err != nil {
			return nil, err
		}
		if idx, ok := byID[ticketID]; ok {
			tickets[idx].Comments = append(tickets[idx].Comments, c)
		}
	}
	return tickets, cRows.Err()
}

func (s *Server) listTicketSummaries(ctx context.Context, statusFilter string, activeOnly bool, needsHumanFilter *bool) ([]TicketSummary, error) {
	tickets, err := s.listTickets(ctx, statusFilter, activeOnly, needsHumanFilter)
	if err != nil {
		return nil, err
	}
	out := make([]TicketSummary, len(tickets))
	for i, t := range tickets {
		out[i] = TicketSummary{
			ID:           t.ID,
			Title:        t.Title,
			Status:       t.Status,
			Position:     t.Position,
			NeedsHuman:   t.NeedsHuman,
			Author:       t.Author,
			UpdatedAt:    t.UpdatedAt,
			CompletedAt:  t.CompletedAt,
			CommentCount: len(t.Comments),
		}
	}
	return out, nil
}

func (s *Server) getTicket(ctx context.Context, id string) (Ticket, error) {
	ticket, err := s.loadTicket(ctx, s.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, errNotFound
	}
	return ticket, err
}

func (s *Server) createTicket(ctx context.Context, req createTicketReq, actor string) (Ticket, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return Ticket{}, fmt.Errorf("%w: title is required", errBadRequest)
	}
	status := req.Status
	if status == "" {
		status = "backlog"
	}
	if !validStatuses[status] {
		return Ticket{}, fmt.Errorf("%w: invalid status %q (use backlog, in_progress, blocked, done)", errBadRequest, status)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()

	id, err := nextTicketIDTx(ctx, tx)
	if err != nil {
		return Ticket{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tickets SET position = position + 1 WHERE status = ?`, status); err != nil {
		return Ticket{}, err
	}

	now := nowISO()
	var completedAt *string
	if status == "done" {
		v := now
		completedAt = &v
	}

	ticket := Ticket{
		ID:          id,
		Title:       title,
		Status:      status,
		Position:    0,
		Description: req.Description,
		NeedsHuman:  req.NeedsHuman,
		Author:      actor,
		UpdatedAt:   now,
		CompletedAt: completedAt,
		Comments:    make([]TicketComment, 0),
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO tickets (id, title, status, position, description, needs_human, author, updated_at, completed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ticket.ID,
		ticket.Title,
		ticket.Status,
		ticket.Position,
		ticket.Description,
		boolToInt(ticket.NeedsHuman),
		ticket.Author,
		ticket.UpdatedAt,
		nullableString(ticket.CompletedAt),
	)
	if err != nil {
		return Ticket{}, err
	}
	if err := indexTicketTx(ctx, tx, ticket.ID); err != nil {
		return Ticket{}, err
	}
	if err := tx.Commit(); err != nil {
		return Ticket{}, err
	}
	return ticket, nil
}

func (s *Server) patchTicket(ctx context.Context, id string, req patchTicketReq, actor string) (Ticket, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()

	ticket, err := s.loadTicket(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, errNotFound
	}
	if err != nil {
		return Ticket{}, err
	}

	prevTitle := ticket.Title
	prevDesc := ticket.Description
	prevStatus := ticket.Status
	prevNeedsHuman := ticket.NeedsHuman
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if t == "" {
			return Ticket{}, fmt.Errorf("%w: title cannot be empty", errBadRequest)
		}
		ticket.Title = t
	}
	if req.Description != nil {
		ticket.Description = *req.Description
	}
	if req.NeedsHuman != nil {
		ticket.NeedsHuman = *req.NeedsHuman
	}
	if req.Status != nil {
		if !validStatuses[*req.Status] {
			return Ticket{}, fmt.Errorf("%w: invalid status %q (use backlog, in_progress, blocked, done)", errBadRequest, *req.Status)
		}
		ticket.Status = *req.Status
	}

	now := nowISO()
	if ticket.Status == "done" && (prevStatus != "done" || ticket.CompletedAt == nil) {
		v := now
		ticket.CompletedAt = &v
	} else if ticket.Status != "done" {
		ticket.CompletedAt = nil
	}

	meaningfulChange := ticket.Title != prevTitle ||
		ticket.Description != prevDesc ||
		ticket.Status != prevStatus ||
		ticket.NeedsHuman != prevNeedsHuman

	reposition := req.Position != nil || ticket.Status != prevStatus
	targetPos := ticket.Position
	if req.Position != nil {
		targetPos = *req.Position
	} else if ticket.Status != prevStatus {
		targetPos = 0
	}

	if meaningfulChange {
		ticket.Author = actor
		ticket.UpdatedAt = now
		_, err = tx.ExecContext(
			ctx,
			`UPDATE tickets
			 SET title = ?, status = ?, description = ?, needs_human = ?, author = ?, updated_at = ?, completed_at = ?
			 WHERE id = ?`,
			ticket.Title,
			ticket.Status,
			ticket.Description,
			boolToInt(ticket.NeedsHuman),
			ticket.Author,
			ticket.UpdatedAt,
			nullableString(ticket.CompletedAt),
			ticket.ID,
		)
		if err != nil {
			return Ticket{}, err
		}
	}

	if reposition {
		finalPos, err := reorderColumnTx(ctx, tx, ticket.Status, ticket.ID, targetPos)
		if err != nil {
			return Ticket{}, err
		}
		ticket.Position = finalPos
		if prevStatus != ticket.Status {
			if err := compactColumnTx(ctx, tx, prevStatus); err != nil {
				return Ticket{}, err
			}
		}
	}

	if err := indexTicketTx(ctx, tx, ticket.ID); err != nil {
		return Ticket{}, err
	}
	if err := tx.Commit(); err != nil {
		return Ticket{}, err
	}
	return ticket, nil
}

func (s *Server) deleteTicket(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `DELETE FROM tickets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return errNotFound
	}
	if err := deleteTicketIndexTx(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) addComment(ctx context.Context, ticketID, rawBody, actor string) (TicketComment, error) {
	body := strings.TrimSpace(rawBody)
	if body == "" {
		return TicketComment{}, fmt.Errorf("%w: body is required", errBadRequest)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TicketComment{}, err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM tickets WHERE id = ?`, ticketID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return TicketComment{}, errNotFound
	} else if err != nil {
		return TicketComment{}, err
	}

	createdAt := nowISO()
	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO ticket_comments (ticket_id, author, body, created_at) VALUES (?, ?, ?, ?)`,
		ticketID,
		actor,
		body,
		createdAt,
	)
	if err != nil {
		return TicketComment{}, err
	}
	commentID, _ := res.LastInsertId()

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE tickets SET author = ?, updated_at = ? WHERE id = ?`,
		actor,
		createdAt,
		ticketID,
	); err != nil {
		return TicketComment{}, err
	}
	if err := indexTicketTx(ctx, tx, ticketID); err != nil {
		return TicketComment{}, err
	}
	if err := tx.Commit(); err != nil {
		return TicketComment{}, err
	}

	return TicketComment{
		ID:        commentID,
		Author:    actor,
		Body:      body,
		CreatedAt: createdAt,
	}, nil
}

func (s *Server) handleListTickets(w http.ResponseWriter, r *http.Request) {
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	activeOnly := isTruthy(r.URL.Query().Get("active"))
	needsHumanFilter, err := parseOptionalBool(r.URL.Query().Get("needsHuman"))
	if err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}

	if isTruthy(r.URL.Query().Get("summary")) {
		summaries, err := s.listTicketSummaries(r.Context(), statusFilter, activeOnly, needsHumanFilter)
		if errors.Is(err, errBadRequest) {
			writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load ticket summaries")
			return
		}
		writeJSON(w, http.StatusOK, summaries)
		return
	}

	tickets, err := s.listTickets(r.Context(), statusFilter, activeOnly, needsHumanFilter)
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load tickets")
		return
	}
	writeJSON(w, http.StatusOK, tickets)
}

func (s *Server) handleGetTicket(w http.ResponseWriter, r *http.Request) {
	ticket, err := s.getTicket(r.Context(), r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "ticket not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load ticket")
		return
	}
	writeJSON(w, http.StatusOK, ticket)
}

func (s *Server) handleCreateTicket(w http.ResponseWriter, r *http.Request) {
	var req createTicketReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ticket, err := s.createTicket(r.Context(), req, s.actorFromRequest(r))
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create ticket")
		return
	}
	writeJSON(w, http.StatusCreated, ticket)
}

func (s *Server) handlePatchTicket(w http.ResponseWriter, r *http.Request) {
	var req patchTicketReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ticket, err := s.patchTicket(r.Context(), r.PathValue("id"), req, s.actorFromRequest(r))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "ticket not found")
		return
	}
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update ticket")
		return
	}
	writeJSON(w, http.StatusOK, ticket)
}

func (s *Server) handleDeleteTicket(w http.ResponseWriter, r *http.Request) {
	err := s.deleteTicket(r.Context(), r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "ticket not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete ticket")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAddComment(w http.ResponseWriter, r *http.Request) {
	var req createCommentReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	comment, err := s.addComment(r.Context(), r.PathValue("id"), req.Body, s.actorFromRequest(r))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "ticket not found")
		return
	}
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add comment")
		return
	}
	writeJSON(w, http.StatusCreated, comment)
}

func nullableString(p *string) sql.NullString {
	if p == nil || *p == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

type queryRunner interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Server) loadTicket(ctx context.Context, q queryRunner, id string) (Ticket, error) {
	var t Ticket
	var needsHuman int
	var completedAt sql.NullString
	err := q.QueryRowContext(
		ctx,
		`SELECT id, title, status, position, description, needs_human, author, updated_at, completed_at
		 FROM tickets WHERE id = ?`,
		id,
	).Scan(&t.ID, &t.Title, &t.Status, &t.Position, &t.Description, &needsHuman, &t.Author, &t.UpdatedAt, &completedAt)
	if err != nil {
		return Ticket{}, err
	}
	t.NeedsHuman = needsHuman != 0
	if completedAt.Valid && completedAt.String != "" {
		v := completedAt.String
		t.CompletedAt = &v
	}
	t.Comments = make([]TicketComment, 0)

	rows, err := q.QueryContext(
		ctx,
		`SELECT id, author, body, created_at FROM ticket_comments WHERE ticket_id = ? ORDER BY id ASC`,
		id,
	)
	if err != nil {
		return Ticket{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var c TicketComment
		if err := rows.Scan(&c.ID, &c.Author, &c.Body, &c.CreatedAt); err != nil {
			return Ticket{}, err
		}
		t.Comments = append(t.Comments, c)
	}
	return t, rows.Err()
}

func nextTicketIDTx(ctx context.Context, tx *sql.Tx) (string, error) {
	var raw string
	var n int
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'ticket_seq'`).Scan(&raw)
	if err == nil {
		n, _ = strconv.Atoi(raw)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	n++
	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO meta (key, value) VALUES ('ticket_seq', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		strconv.Itoa(n),
	)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("STK-%d", n), nil
}

func reorderColumnTx(ctx context.Context, tx *sql.Tx, status, movedID string, targetPos int) (int, error) {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id FROM tickets WHERE status = ? AND id != ? ORDER BY position ASC, updated_at DESC`,
		status,
		movedID,
	)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	if targetPos < 0 {
		targetPos = 0
	}
	if targetPos > len(ids) {
		targetPos = len(ids)
	}

	ordered := make([]string, 0, len(ids)+1)
	ordered = append(ordered, ids[:targetPos]...)
	ordered = append(ordered, movedID)
	ordered = append(ordered, ids[targetPos:]...)

	for i, id := range ordered {
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET position = ? WHERE id = ?`, i, id); err != nil {
			return 0, err
		}
	}
	return targetPos, nil
}

func compactColumnTx(ctx context.Context, tx *sql.Tx, status string) error {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id FROM tickets WHERE status = ? ORDER BY position ASC, updated_at DESC`,
		status,
	)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET position = ? WHERE id = ?`, i, id); err != nil {
			return err
		}
	}
	return nil
}
