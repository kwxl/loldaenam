package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestStoreReservationLimitsAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot.db")
	st, err := New(path)
	if err != nil {
		t.Fatalf("New store: %v", err)
	}

	if _, err := st.SetNoticeChannel("g1", "c-notice"); err != nil {
		t.Fatalf("SetNoticeChannel: %v", err)
	}
	if _, err := st.SetWaitingVoiceChannel("g1", "c-voice"); err != nil {
		t.Fatalf("SetWaitingVoiceChannel: %v", err)
	}

	res1 := &Reservation{
		ID:           "r1",
		GuildID:      "g1",
		HostID:       "u1",
		Title:        "u1님의 내전",
		ScheduledAt:  "2026-12-10 20:00",
		Participants: []string{"u1"},
		Status:       StatusOpen,
		CreatedAt:    time.Now(),
	}
	if err := st.CreateReservation(res1); err != nil {
		t.Fatalf("CreateReservation r1: %v", err)
	}

	// Same host cannot hold two active reservations simultaneously.
	resDup := &Reservation{ID: "r2", GuildID: "g1", HostID: "u1", Status: StatusOpen}
	if err := st.CreateReservation(resDup); !errors.Is(err, ErrHostHasActiveReservation) {
		t.Fatalf("expected ErrHostHasActiveReservation, got %v", err)
	}

	// Join, duplicate join (no-op), and leave participant.
	updated, changed, err := st.SetParticipant("r1", "u2", true)
	if err != nil || !changed || !slices.Equal(updated.Participants, []string{"u1", "u2"}) {
		t.Fatalf("join u2: updated=%+v changed=%v err=%v", updated, changed, err)
	}
	_, changed, err = st.SetParticipant("r1", "u2", true)
	if err != nil || changed {
		t.Fatalf("duplicate join u2: changed=%v err=%v", changed, err)
	}
	updated, changed, err = st.SetParticipant("r1", "u2", false)
	if err != nil || !changed || !slices.Equal(updated.Participants, []string{"u1"}) {
		t.Fatalf("leave u2: updated=%+v changed=%v err=%v", updated, changed, err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	// Reopen SQLite database from disk and verify persistence.
	reloaded, err := New(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer func() { _ = reloaded.Close() }()

	g := reloaded.GetGuildSetting("g1")
	if g.NoticeChannelID != "c-notice" || g.WaitingVoiceChannelID != "c-voice" {
		t.Fatalf("unexpected guild setting after reopen: %+v", g)
	}

	active, ok := reloaded.GetHostActiveReservation("g1", "u1")
	if !ok || active.ID != "r1" || !slices.Equal(active.Participants, []string{"u1"}) {
		t.Fatalf("unexpected active reservation after reopen: ok=%v res=%+v", ok, active)
	}

	// Finishing r1 lifts the partial unique constraint so host u1 can reserve again.
	if err := reloaded.SetReservationStatus("r1", StatusFinished); err != nil {
		t.Fatalf("finish r1: %v", err)
	}
	if err := reloaded.CreateReservation(resDup); err != nil {
		t.Fatalf("expected new reservation after finish, got %v", err)
	}

	// Deleting r2 removes it and allows creating another reservation.
	if err := reloaded.DeleteReservation("r2"); err != nil {
		t.Fatalf("DeleteReservation r2: %v", err)
	}
	if _, ok := reloaded.GetReservation("r2"); ok {
		t.Fatal("expected r2 to be deleted")
	}
	if err := reloaded.DeleteReservation("r2"); !errors.Is(err, ErrReservationNotFound) {
		t.Fatalf("expected ErrReservationNotFound on second delete, got %v", err)
	}
}
