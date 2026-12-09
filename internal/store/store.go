package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrHostHasActiveReservation = errors.New("host already has an active reservation")
	ErrReservationNotFound      = errors.New("reservation not found")
	ErrReservationClosed        = errors.New("reservation is no longer accepting changes")
)

type ReservationStatus string

const (
	StatusOpen     ReservationStatus = "open"
	StatusRunning  ReservationStatus = "running"
	StatusFinished ReservationStatus = "finished"
)

type GuildSetting struct {
	NoticeChannelID       string
	WaitingVoiceChannelID string
}

type Reservation struct {
	ID           string
	GuildID      string
	HostID       string
	Title        string
	ScheduledAt  string
	ChannelID    string
	MessageID    string
	Participants []string
	Status       ReservationStatus
	CreatedAt    time.Time
}

func (r *Reservation) Clone() *Reservation {
	cp := *r
	cp.Participants = slices.Clone(r.Participants)
	return &cp
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS guild_settings (
	guild_id TEXT PRIMARY KEY,
	notice_channel_id TEXT NOT NULL DEFAULT '',
	waiting_voice_channel_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS reservations (
	id TEXT PRIMARY KEY,
	guild_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	title TEXT NOT NULL,
	scheduled_at TEXT NOT NULL,
	channel_id TEXT NOT NULL DEFAULT '',
	message_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_reservations_active_host
	ON reservations (guild_id, host_id)
	WHERE status != 'finished';

CREATE TABLE IF NOT EXISTS reservation_participants (
	reservation_id TEXT NOT NULL,
	user_id TEXT NOT NULL,
	joined_at INTEGER NOT NULL,
	PRIMARY KEY (reservation_id, user_id),
	FOREIGN KEY (reservation_id) REFERENCES reservations(id) ON DELETE CASCADE
);
`

type Store struct {
	db *sql.DB
}

func New(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create sqlite directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}

	// Single writer connection prevents SQLITE_BUSY contention and preserves connection pragmas.
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply sqlite pragma %q: %w", p, err)
		}
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate sqlite schema: %w", err)
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) GetGuildSetting(guildID string) GuildSetting {
	var g GuildSetting
	err := s.db.QueryRow(
		`SELECT notice_channel_id, waiting_voice_channel_id FROM guild_settings WHERE guild_id = ?`,
		guildID,
	).Scan(&g.NoticeChannelID, &g.WaitingVoiceChannelID)
	if err != nil {
		return GuildSetting{}
	}
	return g
}

func (s *Store) SetNoticeChannel(guildID, channelID string) (GuildSetting, error) {
	_, err := s.db.Exec(
		`INSERT INTO guild_settings (guild_id, notice_channel_id)
		 VALUES (?, ?)
		 ON CONFLICT(guild_id) DO UPDATE SET notice_channel_id = excluded.notice_channel_id`,
		guildID, channelID,
	)
	if err != nil {
		return GuildSetting{}, fmt.Errorf("upsert notice channel: %w", err)
	}
	return s.GetGuildSetting(guildID), nil
}

func (s *Store) SetWaitingVoiceChannel(guildID, channelID string) (GuildSetting, error) {
	_, err := s.db.Exec(
		`INSERT INTO guild_settings (guild_id, waiting_voice_channel_id)
		 VALUES (?, ?)
		 ON CONFLICT(guild_id) DO UPDATE SET waiting_voice_channel_id = excluded.waiting_voice_channel_id`,
		guildID, channelID,
	)
	if err != nil {
		return GuildSetting{}, fmt.Errorf("upsert waiting voice channel: %w", err)
	}
	return s.GetGuildSetting(guildID), nil
}

func (s *Store) GetHostActiveReservation(guildID, hostID string) (*Reservation, bool) {
	var id string
	err := s.db.QueryRow(
		`SELECT id FROM reservations WHERE guild_id = ? AND host_id = ? AND status != ? LIMIT 1`,
		guildID, hostID, string(StatusFinished),
	).Scan(&id)
	if err != nil {
		return nil, false
	}
	return s.GetReservation(id)
}

func (s *Store) GetReservation(id string) (*Reservation, bool) {
	res, err := queryReservation(s.db, id)
	if err != nil {
		return nil, false
	}
	return res, true
}

func (s *Store) CreateReservation(res *Reservation) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var existingID string
	err = tx.QueryRow(
		`SELECT id FROM reservations WHERE guild_id = ? AND host_id = ? AND status != ? LIMIT 1`,
		res.GuildID, res.HostID, string(StatusFinished),
	).Scan(&existingID)
	if err == nil {
		return ErrHostHasActiveReservation
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check active reservation: %w", err)
	}

	createdAt := res.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}

	_, err = tx.Exec(
		`INSERT INTO reservations (id, guild_id, host_id, title, scheduled_at, channel_id, message_id, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		res.ID, res.GuildID, res.HostID, res.Title, res.ScheduledAt,
		res.ChannelID, res.MessageID, string(res.Status), createdAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("insert reservation: %w", err)
	}

	baseTime := time.Now().UnixNano()
	for idx, uid := range res.Participants {
		_, err = tx.Exec(
			`INSERT OR IGNORE INTO reservation_participants (reservation_id, user_id, joined_at) VALUES (?, ?, ?)`,
			res.ID, uid, baseTime+int64(idx),
		)
		if err != nil {
			return fmt.Errorf("insert participant %s: %w", uid, err)
		}
	}

	return tx.Commit()
}

func (s *Store) UpdateReservationMessage(id, channelID, messageID string) error {
	result, err := s.db.Exec(
		`UPDATE reservations SET channel_id = ?, message_id = ? WHERE id = ?`,
		channelID, messageID, id,
	)
	if err != nil {
		return fmt.Errorf("update reservation message: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return ErrReservationNotFound
	}
	return nil
}

func (s *Store) SetReservationStatus(id string, status ReservationStatus) error {
	result, err := s.db.Exec(
		`UPDATE reservations SET status = ? WHERE id = ?`,
		string(status), id,
	)
	if err != nil {
		return fmt.Errorf("update reservation status: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return ErrReservationNotFound
	}
	return nil
}

func (s *Store) DeleteReservation(id string) error {
	result, err := s.db.Exec(`DELETE FROM reservations WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete reservation: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return ErrReservationNotFound
	}
	return nil
}

func (s *Store) SetParticipant(id, userID string, join bool) (*Reservation, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var statusStr string
	err = tx.QueryRow(`SELECT status FROM reservations WHERE id = ?`, id).Scan(&statusStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrReservationNotFound
	}
	if err != nil {
		return nil, false, fmt.Errorf("query reservation status: %w", err)
	}
	if ReservationStatus(statusStr) != StatusOpen {
		return nil, false, ErrReservationClosed
	}

	var result sql.Result
	if join {
		result, err = tx.Exec(
			`INSERT OR IGNORE INTO reservation_participants (reservation_id, user_id, joined_at) VALUES (?, ?, ?)`,
			id, userID, time.Now().UnixNano(),
		)
	} else {
		result, err = tx.Exec(
			`DELETE FROM reservation_participants WHERE reservation_id = ? AND user_id = ?`,
			id, userID,
		)
	}
	if err != nil {
		return nil, false, fmt.Errorf("update participant: %w", err)
	}

	affected, _ := result.RowsAffected()
	changed := affected > 0

	res, err := queryReservation(tx, id)
	if err != nil {
		return nil, false, err
	}

	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("commit tx: %w", err)
	}

	return res, changed, nil
}

type queryable interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
}

func queryReservation(q queryable, id string) (*Reservation, error) {
	var (
		res          Reservation
		statusStr    string
		createdAtStr string
	)
	err := q.QueryRow(
		`SELECT id, guild_id, host_id, title, scheduled_at, channel_id, message_id, status, created_at
		 FROM reservations WHERE id = ?`,
		id,
	).Scan(
		&res.ID, &res.GuildID, &res.HostID, &res.Title, &res.ScheduledAt,
		&res.ChannelID, &res.MessageID, &statusStr, &createdAtStr,
	)
	if err != nil {
		return nil, err
	}
	res.Status = ReservationStatus(statusStr)
	res.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAtStr)

	rows, err := q.Query(
		`SELECT user_id FROM reservation_participants WHERE reservation_id = ? ORDER BY joined_at ASC`,
		id,
	)
	if err != nil {
		return nil, fmt.Errorf("query participants: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		res.Participants = append(res.Participants, uid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &res, nil
}
