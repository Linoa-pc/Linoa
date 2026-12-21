package store

import (
	"context"
	"database/sql"
	"errors"
)

// Report is a moderation report filed against a message.
type Report struct {
	ReportID       string
	CommunityID    string
	ChannelID      string
	MessageEventID string
	ReporterHandle string
	Reason         string
	Status         string
	CreatedAt      string
	ResolvedBy     *string
	ResolvedAt     *string
	ResolutionNote *string
}

const reportColumns = `report_id, community_id, channel_id, message_event_id, reporter_handle, reason, status, created_at, resolved_by, resolved_at, resolution_note`

func scanReport(r rowScanner) (*Report, error) {
	var rep Report
	var resolvedBy, resolvedAt, note sql.NullString
	if err := r.Scan(
		&rep.ReportID, &rep.CommunityID, &rep.ChannelID, &rep.MessageEventID,
		&rep.ReporterHandle, &rep.Reason, &rep.Status, &rep.CreatedAt,
		&resolvedBy, &resolvedAt, &note,
	); err != nil {
		return nil, err
	}
	rep.ResolvedBy = nullStr(resolvedBy)
	rep.ResolvedAt = nullStr(resolvedAt)
	rep.ResolutionNote = nullStr(note)
	return &rep, nil
}

func (s *Store) findReportByReporter(ctx context.Context, communityID, eventID, reporter string) (*Report, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+reportColumns+` FROM message_reports
		 WHERE community_id = ? AND message_event_id = ? AND reporter_handle = ?`,
		communityID, eventID, reporter,
	)
	rep, err := scanReport(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return rep, nil
}

// CreateReport inserts a report. If the reporter has already reported this
// message, the existing report is returned with created=false.
func (s *Store) CreateReport(ctx context.Context, rep *Report) (*Report, bool, error) {
	if existing, err := s.findReportByReporter(ctx, rep.CommunityID, rep.MessageEventID, rep.ReporterHandle); err == nil {
		return existing, false, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, false, err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO message_reports (`+reportColumns+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rep.ReportID, rep.CommunityID, rep.ChannelID, rep.MessageEventID,
		rep.ReporterHandle, rep.Reason, rep.Status, rep.CreatedAt,
		nullablePtr(rep.ResolvedBy), nullablePtr(rep.ResolvedAt), nullablePtr(rep.ResolutionNote),
	)
	if isUniqueErr(err) {
		if existing, ferr := s.findReportByReporter(ctx, rep.CommunityID, rep.MessageEventID, rep.ReporterHandle); ferr == nil {
			return existing, false, nil
		}
		return nil, false, ErrConflict
	}
	if err != nil {
		return nil, false, err
	}
	return rep, true, nil
}

func (s *Store) GetReport(ctx context.Context, communityID, reportID string) (*Report, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+reportColumns+` FROM message_reports WHERE report_id = ? AND community_id = ?`,
		reportID, communityID,
	)
	rep, err := scanReport(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return rep, nil
}

func (s *Store) ListReports(ctx context.Context, communityID, status string, limit int) ([]*Report, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	query := `SELECT ` + reportColumns + ` FROM message_reports WHERE community_id = ?`
	args := []any{communityID}
	if status != "" && status != "all" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC, rowid DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Report
	for rows.Next() {
		rep, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rep)
	}
	return out, rows.Err()
}

func (s *Store) UpdateReport(ctx context.Context, communityID, reportID, status string, resolvedBy, resolvedAt, note *string) (*Report, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE message_reports SET status = ?, resolved_by = ?, resolved_at = ?, resolution_note = ?
		 WHERE report_id = ? AND community_id = ?`,
		status, nullablePtr(resolvedBy), nullablePtr(resolvedAt), nullablePtr(note), reportID, communityID,
	)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	return s.GetReport(ctx, communityID, reportID)
}
