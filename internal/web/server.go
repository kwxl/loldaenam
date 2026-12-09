package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	reservationTokenTTL = 15 * time.Minute
	teamBoardTTL        = 2 * time.Hour
	teamSize            = 5
)

type ReservationSubmission struct {
	GuildID     string
	HostID      string
	HostName    string
	Title       string
	ScheduledAt string
}

type Member struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type TeamAssignment struct {
	Team1      []string
	Team2      []string
	Spectators []string
}

type ReservationTokenRequest struct {
	GuildID  string
	HostID   string
	HostName string
	OnSubmit func(ctx context.Context, sub ReservationSubmission) error
}

type TeamBoardRequest struct {
	Title    string
	HostName string
	Members  []Member
	OnStart  func(ctx context.Context, assignment TeamAssignment) error
}

type reservationToken struct {
	GuildID   string
	HostID    string
	HostName  string
	ExpiresAt time.Time
	Used      bool
	OnSubmit  func(ctx context.Context, sub ReservationSubmission) error
}

type teamBoard struct {
	ID        string
	EditToken string
	Title     string
	HostName  string
	Pool      []Member
	Team1     []Member
	Team2     []Member
	Started   bool
	Closed    bool
	ExpiresAt time.Time
	OnStart   func(ctx context.Context, assignment TeamAssignment) error
	subs      map[chan []byte]struct{}
}

type boardSnapshot struct {
	Title    string   `json:"title"`
	HostName string   `json:"hostName"`
	Pool     []Member `json:"pool"`
	Team1    []Member `json:"team1"`
	Team2    []Member `json:"team2"`
	Started  bool     `json:"started"`
	Closed   bool     `json:"closed"`
}

type Server struct {
	addr    string
	baseURL string
	logger  *slog.Logger

	mu                sync.Mutex
	reservationTokens map[string]*reservationToken
	teamBoards        map[string]*teamBoard

	reserveTmpl *template.Template
	doneTmpl    *template.Template
	errorTmpl   *template.Template
	teamTmpl    *template.Template
}

func NewServer(addr, baseURL string, logger *slog.Logger) (*Server, error) {
	reserveTmpl, err := template.New("reserve").Parse(reservePageHTML)
	if err != nil {
		return nil, fmt.Errorf("parse reserve template: %w", err)
	}
	doneTmpl, err := template.New("done").Parse(donePageHTML)
	if err != nil {
		return nil, fmt.Errorf("parse done template: %w", err)
	}
	errorTmpl, err := template.New("error").Parse(errorPageHTML)
	if err != nil {
		return nil, fmt.Errorf("parse error template: %w", err)
	}
	teamTmpl, err := template.New("team").Parse(teamPageHTML)
	if err != nil {
		return nil, fmt.Errorf("parse team template: %w", err)
	}

	return &Server{
		addr:              addr,
		baseURL:           strings.TrimRight(baseURL, "/"),
		logger:            logger,
		reservationTokens: make(map[string]*reservationToken),
		teamBoards:        make(map[string]*teamBoard),
		reserveTmpl:       reserveTmpl,
		doneTmpl:          doneTmpl,
		errorTmpl:         errorTmpl,
		teamTmpl:          teamTmpl,
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /reserve/{token}", s.handleReserveGet)
	mux.HandleFunc("POST /reserve/{token}", s.handleReservePost)
	mux.HandleFunc("GET /teams/{boardID}", s.handleTeamsGet)
	mux.HandleFunc("GET /teams/{boardID}/events", s.handleTeamsEvents)
	mux.HandleFunc("POST /teams/{boardID}/move", s.handleTeamsMove)
	mux.HandleFunc("POST /teams/{boardID}/start", s.handleTeamsStart)
	return mux
}

func (s *Server) Run(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("web server listening", "addr", s.addr, "base_url", s.baseURL)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

func (s *Server) CreateReservationToken(req ReservationTokenRequest) (string, error) {
	token, err := randomHex(24)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneExpiredLocked()
	// Invalidate any previous unused reservation token by the same host in the same guild.
	for k, existing := range s.reservationTokens {
		if existing.GuildID == req.GuildID && existing.HostID == req.HostID {
			delete(s.reservationTokens, k)
		}
	}

	s.reservationTokens[token] = &reservationToken{
		GuildID:   req.GuildID,
		HostID:    req.HostID,
		HostName:  req.HostName,
		ExpiresAt: time.Now().Add(reservationTokenTTL),
		OnSubmit:  req.OnSubmit,
	}

	return fmt.Sprintf("%s/reserve/%s", s.baseURL, token), nil
}

func (s *Server) CreateTeamBoard(req TeamBoardRequest) (boardID, publicURL, hostURL string, err error) {
	boardID, err = randomHex(16)
	if err != nil {
		return "", "", "", err
	}
	editToken, err := randomHex(24)
	if err != nil {
		return "", "", "", err
	}

	b := &teamBoard{
		ID:        boardID,
		EditToken: editToken,
		Title:     req.Title,
		HostName:  req.HostName,
		Pool:      slices.Clone(req.Members),
		Team1:     []Member{},
		Team2:     []Member{},
		ExpiresAt: time.Now().Add(teamBoardTTL),
		OnStart:   req.OnStart,
		subs:      make(map[chan []byte]struct{}),
	}

	s.mu.Lock()
	s.pruneExpiredLocked()
	s.teamBoards[boardID] = b
	s.mu.Unlock()

	publicURL = fmt.Sprintf("%s/teams/%s", s.baseURL, boardID)
	hostURL = fmt.Sprintf("%s/teams/%s?key=%s", s.baseURL, boardID, editToken)
	return boardID, publicURL, hostURL, nil
}

// SyncTeamBoardMembers updates an open board when players join or leave voice mid-draft.
func (s *Server) SyncTeamBoardMembers(boardID string, active []Member) {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ok := s.teamBoards[boardID]
	if !ok || b.Started || b.Closed {
		return
	}

	activeMap := make(map[string]Member, len(active))
	for _, m := range active {
		activeMap[m.ID] = m
	}

	seen := make(map[string]bool, len(active))
	filter := func(list []Member) []Member {
		out := make([]Member, 0, len(list))
		for _, m := range list {
			if fresh, ok := activeMap[m.ID]; ok {
				out = append(out, fresh)
				seen[m.ID] = true
			}
		}
		return out
	}

	b.Team1 = filter(b.Team1)
	b.Team2 = filter(b.Team2)
	b.Pool = filter(b.Pool)

	for _, m := range active {
		if !seen[m.ID] {
			b.Pool = append(b.Pool, m)
		}
	}

	s.broadcastLocked(b)
}

func (s *Server) CloseTeamBoard(boardID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ok := s.teamBoards[boardID]
	if !ok {
		return
	}
	b.Closed = true
	s.broadcastLocked(b)
}

func (s *Server) handleReserveGet(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")

	s.mu.Lock()
	rt, ok := s.reservationTokens[token]
	valid := ok && !rt.Used && time.Now().Before(rt.ExpiresAt)
	hostName := ""
	if valid {
		hostName = rt.HostName
	}
	s.mu.Unlock()

	if !valid {
		s.renderError(w, http.StatusGone, "만료되었거나 이미 사용된 예약 링크입니다.")
		return
	}

	now := time.Now()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.reserveTmpl.Execute(w, map[string]any{
		"DefaultTitle": fmt.Sprintf("%s님의 내전", hostName),
		"DefaultDate":  now.Format("2006-01-02"),
		"DefaultTime":  "20:00",
		"Error":        "",
	})
}

func (s *Server) handleReservePost(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")

	if err := r.ParseForm(); err != nil {
		s.renderError(w, http.StatusBadRequest, "요청 형식이 올바르지 않습니다.")
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	dateStr := strings.TrimSpace(r.FormValue("date"))
	timeStr := strings.TrimSpace(r.FormValue("time"))

	s.mu.Lock()
	rt, ok := s.reservationTokens[token]
	if !ok || rt.Used || !time.Now().Before(rt.ExpiresAt) {
		s.mu.Unlock()
		s.renderError(w, http.StatusGone, "만료되었거나 이미 사용된 예약 링크입니다.")
		return
	}

	if title == "" {
		title = fmt.Sprintf("%s님의 내전", rt.HostName)
	}
	if dateStr == "" || timeStr == "" {
		hostName := rt.HostName
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = s.reserveTmpl.Execute(w, map[string]any{
			"DefaultTitle": title,
			"DefaultDate":  dateStr,
			"DefaultTime":  timeStr,
			"HostName":     hostName,
			"Error":        "날짜와 시간을 모두 입력해주세요.",
		})
		return
	}

	// Mark used before releasing lock to enforce strict single-use under concurrent requests.
	rt.Used = true
	sub := ReservationSubmission{
		GuildID:     rt.GuildID,
		HostID:      rt.HostID,
		HostName:    rt.HostName,
		Title:       title,
		ScheduledAt: fmt.Sprintf("%s %s", dateStr, timeStr),
	}
	onSubmit := rt.OnSubmit
	s.mu.Unlock()

	if err := onSubmit(r.Context(), sub); err != nil {
		s.renderError(w, http.StatusConflict, fmt.Sprintf("예약을 등록할 수 없습니다: %v", err))
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.doneTmpl.Execute(w, map[string]any{
		"Title":       sub.Title,
		"ScheduledAt": sub.ScheduledAt,
	})
}

func (s *Server) handleTeamsGet(w http.ResponseWriter, r *http.Request) {
	boardID := r.PathValue("boardID")
	providedKey := r.URL.Query().Get("key")

	s.mu.Lock()
	b, ok := s.teamBoards[boardID]
	if !ok || time.Now().After(b.ExpiresAt) {
		s.mu.Unlock()
		s.renderError(w, http.StatusGone, "만료되었거나 존재하지 않는 팀 구성 링크입니다.")
		return
	}
	isEditor := providedKey != "" && subtle.ConstantTimeCompare([]byte(providedKey), []byte(b.EditToken)) == 1
	snap := snapshotLocked(b)
	s.mu.Unlock()

	snapJSON, _ := json.Marshal(snap)
	editToken := ""
	if isEditor {
		editToken = providedKey
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.teamTmpl.Execute(w, map[string]any{
		"BoardID":     boardID,
		"Title":       snap.Title,
		"HostName":    snap.HostName,
		"IsEditor":    isEditor,
		"EditToken":   editToken,
		"InitialJSON": template.JS(snapJSON),
	})
}

func (s *Server) handleTeamsEvents(w http.ResponseWriter, r *http.Request) {
	boardID := r.PathValue("boardID")
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	s.mu.Lock()
	b, exists := s.teamBoards[boardID]
	if !exists || time.Now().After(b.ExpiresAt) {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	ch := make(chan []byte, 8)
	b.subs[ch] = struct{}{}
	initial, _ := json.Marshal(snapshotLocked(b))
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(b.subs, ch)
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	fmt.Fprintf(w, "data: %s\n\n", initial)
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case payload := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleTeamsMove(w http.ResponseWriter, r *http.Request) {
	boardID := r.PathValue("boardID")
	token := r.Header.Get("X-Edit-Token")

	var req struct {
		UserID string `json:"userId"`
		Target string `json:"target"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "잘못된 요청입니다.")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	b, ok := s.teamBoards[boardID]
	if !ok || time.Now().After(b.ExpiresAt) {
		writeJSONError(w, http.StatusGone, "만료된 팀 구성 보드입니다.")
		return
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(b.EditToken)) != 1 {
		writeJSONError(w, http.StatusForbidden, "주최자만 팀을 수정할 수 있습니다.")
		return
	}
	if b.Started || b.Closed {
		writeJSONError(w, http.StatusConflict, "이미 종료된 팀 구성 보드입니다.")
		return
	}

	member, src := findAndRemoveMember(b, req.UserID)
	if src == "" {
		writeJSONError(w, http.StatusNotFound, "대상을 찾을 수 없습니다.")
		return
	}

	if req.Target == "team1" && len(b.Team1) >= teamSize {
		restoreMember(b, src, member)
		writeJSONError(w, http.StatusConflict, "1팀은 최대 5명까지 배치할 수 있습니다.")
		return
	}
	if req.Target == "team2" && len(b.Team2) >= teamSize {
		restoreMember(b, src, member)
		writeJSONError(w, http.StatusConflict, "2팀은 최대 5명까지 배치할 수 있습니다.")
		return
	}

	switch req.Target {
	case "pool":
		b.Pool = append(b.Pool, member)
	case "team1":
		b.Team1 = append(b.Team1, member)
	case "team2":
		b.Team2 = append(b.Team2, member)
	default:
		restoreMember(b, src, member)
		writeJSONError(w, http.StatusBadRequest, "알 수 없는 보드 대상입니다.")
		return
	}

	s.broadcastLocked(b)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snapshotLocked(b))
}

func (s *Server) handleTeamsStart(w http.ResponseWriter, r *http.Request) {
	boardID := r.PathValue("boardID")
	token := r.Header.Get("X-Edit-Token")

	s.mu.Lock()
	b, ok := s.teamBoards[boardID]
	if !ok || time.Now().After(b.ExpiresAt) {
		s.mu.Unlock()
		writeJSONError(w, http.StatusGone, "만료된 팀 구성 보드입니다.")
		return
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(b.EditToken)) != 1 {
		s.mu.Unlock()
		writeJSONError(w, http.StatusForbidden, "주최자만 경기를 시작할 수 있습니다.")
		return
	}
	if b.Started || b.Closed {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, "이미 시작되었거나 닫힌 보드입니다.")
		return
	}
	if len(b.Team1) != teamSize || len(b.Team2) != teamSize {
		s.mu.Unlock()
		writeJSONError(w, http.StatusBadRequest, "1팀과 2팀에 각각 5명씩 배치해야 시작할 수 있습니다.")
		return
	}

	b.Started = true
	assignment := TeamAssignment{
		Team1:      memberIDs(b.Team1),
		Team2:      memberIDs(b.Team2),
		Spectators: memberIDs(b.Pool),
	}
	onStart := b.OnStart
	s.broadcastLocked(b)
	snap := snapshotLocked(b)
	s.mu.Unlock()

	if err := onStart(r.Context(), assignment); err != nil {
		s.mu.Lock()
		b.Started = false
		s.broadcastLocked(b)
		s.mu.Unlock()
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("경기를 시작할 수 없습니다: %v", err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snap)
}

func (s *Server) renderError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = s.errorTmpl.Execute(w, map[string]any{"Message": msg})
}

func (s *Server) broadcastLocked(b *teamBoard) {
	payload, err := json.Marshal(snapshotLocked(b))
	if err != nil {
		return
	}
	for ch := range b.subs {
		select {
		case ch <- payload:
		default:
		}
	}
}

func (s *Server) pruneExpiredLocked() {
	now := time.Now()
	for k, rt := range s.reservationTokens {
		if now.After(rt.ExpiresAt) {
			delete(s.reservationTokens, k)
		}
	}
	for k, b := range s.teamBoards {
		if now.After(b.ExpiresAt) {
			delete(s.teamBoards, k)
		}
	}
}

func snapshotLocked(b *teamBoard) boardSnapshot {
	return boardSnapshot{
		Title:    b.Title,
		HostName: b.HostName,
		Pool:     slices.Clone(b.Pool),
		Team1:    slices.Clone(b.Team1),
		Team2:    slices.Clone(b.Team2),
		Started:  b.Started,
		Closed:   b.Closed,
	}
}

func findAndRemoveMember(b *teamBoard, userID string) (Member, string) {
	if m, rest, ok := removeFromSlice(b.Pool, userID); ok {
		b.Pool = rest
		return m, "pool"
	}
	if m, rest, ok := removeFromSlice(b.Team1, userID); ok {
		b.Team1 = rest
		return m, "team1"
	}
	if m, rest, ok := removeFromSlice(b.Team2, userID); ok {
		b.Team2 = rest
		return m, "team2"
	}
	return Member{}, ""
}

func restoreMember(b *teamBoard, target string, m Member) {
	switch target {
	case "pool":
		b.Pool = append(b.Pool, m)
	case "team1":
		b.Team1 = append(b.Team1, m)
	case "team2":
		b.Team2 = append(b.Team2, m)
	}
}

func removeFromSlice(list []Member, id string) (Member, []Member, bool) {
	for i, m := range list {
		if m.ID == id {
			return m, slices.Delete(list, i, i+1), true
		}
	}
	return Member{}, list, false
}

func memberIDs(list []Member) []string {
	ids := make([]string, len(list))
	for i, m := range list {
		ids[i] = m.ID
	}
	return ids
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
