package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	srv, err := NewServer(":0", "http://example.test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv
}

func TestReservationTokenSingleUse(t *testing.T) {
	srv := newTestServer(t)
	var got ReservationSubmission
	link, err := srv.CreateReservationToken(ReservationTokenRequest{
		GuildID:  "g1",
		HostID:   "u1",
		HostName: "테스터",
		OnSubmit: func(_ context.Context, sub ReservationSubmission) error {
			got = sub
			return nil
		},
	})
	if err != nil {
		t.Fatalf("CreateReservationToken: %v", err)
	}

	path := strings.TrimPrefix(link, "http://example.test")

	getReq := httptest.NewRequest(http.MethodGet, path, nil)
	getRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), "테스터님의 내전") {
		t.Fatalf("GET reserve status=%d, body missing default title", getRec.Code)
	}

	form := url.Values{"title": {"금요일 내전"}, "date": {"2026-12-10"}, "time": {"21:00"}}

	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("first POST status = %d, want 200", rec.Code)
	}
	if got.Title != "금요일 내전" || got.ScheduledAt != "2026-12-10 21:00" {
		t.Fatalf("unexpected submission: %+v", got)
	}

	// Second use of the same one-time token must fail.
	req2 := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusGone {
		t.Fatalf("second POST status = %d, want 410", rec2.Code)
	}
}

func TestTeamBoardPermissionsAndCapacity(t *testing.T) {
	srv := newTestServer(t)

	members := make([]Member, 11)
	for i := range members {
		members[i] = Member{ID: fmt.Sprintf("u%d", i+1), Name: fmt.Sprintf("Player%d", i+1)}
	}

	var started TeamAssignment
	boardID, _, hostURL, err := srv.CreateTeamBoard(TeamBoardRequest{
		Title:    "테스트 내전",
		HostName: "주최자",
		Members:  members,
		OnStart: func(_ context.Context, a TeamAssignment) error {
			started = a
			return nil
		},
	})
	if err != nil {
		t.Fatalf("CreateTeamBoard: %v", err)
	}

	parsed, _ := url.Parse(hostURL)
	editToken := parsed.Query().Get("key")

	// Verify public viewer page renders in read-only mode and editor page renders with start button.
	viewerRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(viewerRec, httptest.NewRequest(http.MethodGet, "/teams/"+boardID, nil))
	if viewerRec.Code != http.StatusOK || strings.Contains(viewerRec.Body.String(), `id="start-btn"`) {
		t.Fatalf("viewer page status=%d or unexpectedly contains start button", viewerRec.Code)
	}

	editorRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(editorRec, httptest.NewRequest(http.MethodGet, "/teams/"+boardID+"?key="+editToken, nil))
	if editorRec.Code != http.StatusOK || !strings.Contains(editorRec.Body.String(), `id="start-btn"`) {
		t.Fatalf("editor page status=%d or missing start button", editorRec.Code)
	}

	postMove := func(token, userID, target string) int {
		body, _ := json.Marshal(map[string]string{"userId": userID, "target": target})
		req := httptest.NewRequest(http.MethodPost, "/teams/"+boardID+"/move", bytes.NewReader(body))
		if token != "" {
			req.Header.Set("X-Edit-Token", token)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code
	}

	// Viewer without edit token is forbidden.
	if code := postMove("", "u1", "team1"); code != http.StatusForbidden {
		t.Fatalf("unauthenticated move status = %d, want 403", code)
	}

	// Host places 5 in team1 and 5 in team2.
	for i := 1; i <= 5; i++ {
		if code := postMove(editToken, fmt.Sprintf("u%d", i), "team1"); code != http.StatusOK {
			t.Fatalf("move u%d to team1 = %d", i, code)
		}
	}
	// 6th player in team1 must be rejected.
	if code := postMove(editToken, "u6", "team1"); code != http.StatusConflict {
		t.Fatalf("6th member in team1 status = %d, want 409", code)
	}
	for i := 6; i <= 10; i++ {
		if code := postMove(editToken, fmt.Sprintf("u%d", i), "team2"); code != http.StatusOK {
			t.Fatalf("move u%d to team2 = %d", i, code)
		}
	}

	// Viewer cannot start the game.
	reqViewerStart := httptest.NewRequest(http.MethodPost, "/teams/"+boardID+"/start", nil)
	recViewerStart := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recViewerStart, reqViewerStart)
	if recViewerStart.Code != http.StatusForbidden {
		t.Fatalf("viewer start status = %d, want 403", recViewerStart.Code)
	}

	// Host starts the game; u11 remains in pool and becomes spectator.
	reqStart := httptest.NewRequest(http.MethodPost, "/teams/"+boardID+"/start", nil)
	reqStart.Header.Set("X-Edit-Token", editToken)
	recStart := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusOK {
		t.Fatalf("host start status = %d, want 200 (body: %s)", recStart.Code, recStart.Body.String())
	}

	if len(started.Team1) != 5 || len(started.Team2) != 5 || len(started.Spectators) != 1 || started.Spectators[0] != "u11" {
		t.Fatalf("unexpected assignment: %+v", started)
	}

	// Further moves after start must be rejected.
	if code := postMove(editToken, "u1", "pool"); code != http.StatusConflict {
		t.Fatalf("move after start status = %d, want 409", code)
	}
}
