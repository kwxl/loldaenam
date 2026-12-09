package bot

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/kwxl/loldaenam/internal/store"
	"github.com/kwxl/loldaenam/internal/web"
)

const gamePlayerCount = 10

var leaveGraceDuration = 3 * time.Minute

type SessionState string

const (
	StateVerifying    SessionState = "verifying"
	StateTeamSelect   SessionState = "team_select"
	StateManualDraft  SessionState = "manual_draft"
	StateInGame       SessionState = "in_game"
	StateSelectWinner SessionState = "select_winner"
	StatePostGame     SessionState = "post_game"
)

type MemberRole string

const (
	RoleNone      MemberRole = ""
	RolePlayer    MemberRole = "player"
	RoleSpectator MemberRole = "spectator"
	RoleWaitlist  MemberRole = "waitlist"
	RolePending   MemberRole = "pending"
)

type PromptKind string

const (
	PromptSpectateOrWait     PromptKind = "spec_wait"
	PromptJoinSpecOrWait     PromptKind = "join_spec_wait"
	PromptJoinOrSpectateOnly PromptKind = "join_spec"
)

type PlayerStat struct {
	Wins   int
	Losses int
}

type AbsenceTracker struct {
	UserID    string
	MessageID string
	Timer     *time.Timer
	Done      bool
}

type InhouseSession struct {
	mu sync.Mutex

	ID              string
	GuildID         string
	ReservationID   string
	HostID          string
	Title           string
	NoticeChannelID string
	WaitingChannel  string

	State SessionState
	Round int

	Applicants       map[string]bool
	EverParticipated map[string]bool
	ReplacedLeavers  map[string]bool
	Roles            map[string]MemberRole
	PendingPrompts   map[string]PromptKind
	WaitlistQueue    []string
	Absences         map[string]*AbsenceTracker

	Team1          []string
	Team2          []string
	Team1ChannelID string
	Team2ChannelID string
	Team1Score     int
	Team2Score     int
	Stats          map[string]*PlayerStat

	VerifyMsgID string
	BoardID     string
}

func (b *Bot) inhouseCommand() Command {
	dmPerm := false
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:         "내전",
			Description:  "롤 내전 예약 및 진행을 관리합니다",
			DMPermission: &dmPerm,
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionSubCommand,
					Name:        "예약",
					Description: "웹 페이지에서 새로운 내전을 예약합니다",
				},
				{
					Type:        discordgo.ApplicationCommandOptionSubCommand,
					Name:        "시작",
					Description: "예약한 내전을 시작합니다 (주최자 전용)",
				},
				{
					Type:        discordgo.ApplicationCommandOptionSubCommand,
					Name:        "삭제",
					Description: "예약되거나 진행 중인 내전을 삭제합니다",
					Options: []*discordgo.ApplicationCommandOption{
						{
							Type:        discordgo.ApplicationCommandOptionUser,
							Name:        "주최자",
							Description: "삭제할 내전의 주최자 (관리자 전용)",
							Required:    false,
						},
					},
				},
			},
		},
		Handle: func(s *discordgo.Session, i *discordgo.InteractionCreate) error {
			opts := i.ApplicationCommandData().Options
			if len(opts) == 0 {
				return nil
			}
			switch opts[0].Name {
			case "예약":
				return b.handleReserveSubcommand(s, i)
			case "시작":
				return b.handleStartSubcommand(s, i)
			case "삭제":
				return b.handleDeleteSubcommand(s, i, opts[0].Options)
			default:
				return nil
			}
		},
	}
}

func (b *Bot) handleStartSubcommand(s *discordgo.Session, i *discordgo.InteractionCreate) error {
	if i.GuildID == "" {
		return respondEphemeral(s, i, "서버 채널에서만 사용할 수 있습니다.")
	}

	setting := b.store.GetGuildSetting(i.GuildID)
	if setting.NoticeChannelID == "" || setting.WaitingVoiceChannelID == "" {
		return respondEphemeral(s, i, "먼저 관리자가 `/설정`으로 안내 채널과 대기 음성방을 설정해야 합니다.")
	}

	callerID := interactionUserID(i)
	res, ok := b.store.GetHostActiveReservation(i.GuildID, callerID)
	if !ok {
		return respondEphemeral(s, i, "진행할 수 있는 본인의 내전 예약이 없습니다. 먼저 `/내전 예약`으로 예약해주세요.")
	}
	if res.Status == store.StatusRunning {
		return respondEphemeral(s, i, "이미 진행 중인 내전이 있습니다.")
	}

	b.sessionsMu.Lock()
	if _, active := b.sessions[i.GuildID]; active {
		b.sessionsMu.Unlock()
		return respondEphemeral(s, i, "이 서버에서 이미 다른 내전이 진행 중입니다.")
	}

	inVoice := b.getVoiceChannelMembers(i.GuildID, setting.WaitingVoiceChannelID)
	if len(inVoice) < gamePlayerCount {
		b.sessionsMu.Unlock()
		missing := difference(res.Participants, inVoice)
		return respondEphemeral(
			s,
			i,
			fmt.Sprintf(
				"대기 음성방(%s)에 최소 10명이 모여야 내전을 시작할 수 있습니다. (현재 %d명)\n미참여 신청자: %s",
				mentionChannel(setting.WaitingVoiceChannelID),
				len(inVoice),
				formatMentions(missing),
			),
		)
	}

	idBytes := make([]byte, 8)
	if _, err := crand.Read(idBytes); err != nil {
		b.sessionsMu.Unlock()
		return fmt.Errorf("generate session id: %w", err)
	}

	applicants := make(map[string]bool, len(res.Participants))
	for _, uid := range res.Participants {
		applicants[uid] = true
	}

	sess := &InhouseSession{
		ID:               hex.EncodeToString(idBytes),
		GuildID:          i.GuildID,
		ReservationID:    res.ID,
		HostID:           res.HostID,
		Title:            res.Title,
		NoticeChannelID:  setting.NoticeChannelID,
		WaitingChannel:   setting.WaitingVoiceChannelID,
		State:            StateVerifying,
		Applicants:       applicants,
		EverParticipated: make(map[string]bool),
		ReplacedLeavers:  make(map[string]bool),
		Roles:            make(map[string]MemberRole),
		PendingPrompts:   make(map[string]PromptKind),
		Absences:         make(map[string]*AbsenceTracker),
		Stats:            make(map[string]*PlayerStat),
	}

	b.sessions[i.GuildID] = sess
	b.sessionsMu.Unlock()

	if err := b.store.SetReservationStatus(res.ID, store.StatusRunning); err != nil {
		b.logger.Error("mark reservation running", "error", err)
	}
	b.disableReservationMessage(res)

	if err := respondEphemeral(s, i, fmt.Sprintf("**%s** 내전 인원 확인을 시작합니다. %s 채널을 확인하세요.", res.Title, mentionChannel(setting.NoticeChannelID))); err != nil {
		b.logger.Error("respond start command", "error", err)
	}

	b.runVerification(sess, inVoice)
	return nil
}

func (b *Bot) handleDeleteSubcommand(s *discordgo.Session, i *discordgo.InteractionCreate, subOpts []*discordgo.ApplicationCommandInteractionDataOption) error {
	if i.GuildID == "" {
		return respondEphemeral(s, i, "서버 채널에서만 사용할 수 있습니다.")
	}

	callerID := interactionUserID(i)
	targetHostID := callerID
	for _, opt := range subOpts {
		if opt.Name == "주최자" {
			if u := opt.UserValue(s); u != nil {
				targetHostID = u.ID
			}
		}
	}

	if targetHostID != callerID && !isAdmin(i) {
		return respondEphemeral(s, i, "다른 사람의 내전은 서버 관리자만 삭제할 수 있습니다.")
	}

	res, ok := b.store.GetHostActiveReservation(i.GuildID, targetHostID)
	if !ok {
		return respondEphemeral(s, i, "삭제할 활성 내전이 없습니다.")
	}

	// Tear down any actively running session linked to this reservation.
	var runningSess *InhouseSession
	b.sessionsMu.Lock()
	if cur, exists := b.sessions[i.GuildID]; exists && cur.ReservationID == res.ID {
		runningSess = cur
		delete(b.sessions, i.GuildID)
	}
	b.sessionsMu.Unlock()

	if runningSess != nil {
		b.abortRunningSession(s, runningSess, callerID)
	}

	if err := b.store.DeleteReservation(res.ID); err != nil {
		return fmt.Errorf("delete reservation: %w", err)
	}

	if res.ChannelID != "" && res.MessageID != "" {
		if err := s.ChannelMessageDelete(res.ChannelID, res.MessageID); err != nil {
			b.logger.Warn("delete reservation message, falling back to edit", "error", err)
			cancelled := fmt.Sprintf("~~**[내전 예약] %s**~~ (삭제됨)", res.Title)
			_, _ = editMessage(s, res.ChannelID, res.MessageID, cancelled, &[]discordgo.MessageComponent{})
		}
	}

	return respondEphemeral(s, i, fmt.Sprintf("**%s** 내전을 삭제했습니다.", res.Title))
}

func (b *Bot) abortRunningSession(s *discordgo.Session, sess *InhouseSession, actorID string) {
	sess.mu.Lock()
	for _, abs := range sess.Absences {
		if abs.Timer != nil {
			abs.Timer.Stop()
		}
		abs.Done = true
	}
	sess.Absences = make(map[string]*AbsenceTracker)
	boardID := sess.BoardID
	ch1ID := sess.Team1ChannelID
	ch2ID := sess.Team2ChannelID
	sess.Team1ChannelID = ""
	sess.Team2ChannelID = ""
	waitingID := sess.WaitingChannel
	guildID := sess.GuildID
	noticeCh := sess.NoticeChannelID
	title := sess.Title
	sess.mu.Unlock()

	if boardID != "" {
		b.web.CloseTeamBoard(boardID)
	}

	for _, chID := range []string{ch1ID, ch2ID} {
		if chID == "" {
			continue
		}
		for _, uid := range b.getVoiceChannelMembers(guildID, chID) {
			_ = s.GuildMemberMove(guildID, uid, &waitingID)
		}
		_, _ = s.ChannelDelete(chID)
	}

	if noticeCh != "" {
		_, _ = sendMessage(s, noticeCh, fmt.Sprintf("**[%s]** 진행 중이던 내전이 <@%s> 님에 의해 삭제되었습니다.", title, actorID))
	}
}

func (b *Bot) disableReservationMessage(res *store.Reservation) {
	if res.ChannelID == "" || res.MessageID == "" {
		return
	}
	resCopy := res.Clone()
	resCopy.Status = store.StatusRunning
	content, components := buildReservationMessage(resCopy, true)
	_, err := editMessage(b.session, res.ChannelID, res.MessageID, content, &components)
	if err != nil {
		b.logger.Warn("disable reservation buttons", "error", err)
	}
}

func (b *Bot) runVerification(sess *InhouseSession, inVoice []string) {
	type dmTarget struct {
		userID string
		kind   PromptKind
	}

	sess.mu.Lock()
	sess.State = StateVerifying
	sess.VerifyMsgID = ""
	sess.PendingPrompts = make(map[string]PromptKind)

	inVoiceSet := make(map[string]bool, len(inVoice))
	for _, uid := range inVoice {
		inVoiceSet[uid] = true
	}

	// Retain known roles for users still in waiting room; clear users who aren't present.
	for uid, role := range sess.Roles {
		if !inVoiceSet[uid] && role != RoleNone {
			sess.Roles[uid] = RoleNone
		}
	}
	sess.WaitlistQueue = filterPresent(sess.WaitlistQueue, inVoiceSet)

	var presentApplicants, missingApplicants, extras []string
	for uid := range sess.Applicants {
		if inVoiceSet[uid] {
			presentApplicants = append(presentApplicants, uid)
		} else {
			missingApplicants = append(missingApplicants, uid)
		}
	}
	for _, uid := range inVoice {
		if !sess.Applicants[uid] {
			extras = append(extras, uid)
		}
	}

	for _, uid := range presentApplicants {
		sess.Roles[uid] = RolePlayer
		sess.EverParticipated[uid] = true
	}

	var prompts []dmTarget
	for _, uid := range extras {
		// Users who already confirmed a role in a previous round stay in that role.
		if role := sess.Roles[uid]; role == RolePlayer || role == RoleSpectator || role == RoleWaitlist {
			continue
		}

		var kind PromptKind
		switch {
		case len(missingApplicants) == 0:
			// Case 2: All applicants are present, extra people are in the waiting room.
			kind = PromptSpectateOrWait
		case len(inVoice) == gamePlayerCount:
			// Case 3: Some applicants are missing, and others fill the exact 10 slots.
			kind = PromptJoinSpecOrWait
		default:
			// Case 3-1: Some applicants are missing, and total people exceed 10.
			kind = PromptJoinOrSpectateOnly
		}

		sess.Roles[uid] = RolePending
		sess.PendingPrompts[uid] = kind
		prompts = append(prompts, dmTarget{userID: uid, kind: kind})
	}

	// Case 1: No pending prompts and at least 10 confirmed players -> proceed directly to team selection.
	readyForTeams := len(prompts) == 0 && len(sess.activePlayersLocked()) >= gamePlayerCount
	noticeChannel := sess.NoticeChannelID
	sessID := sess.ID
	title := sess.Title
	sess.mu.Unlock()

	if readyForTeams {
		b.transitionToTeamSelect(sess)
		return
	}

	if len(prompts) > 0 {
		msgContent := b.buildVerificationStatus(sess)
		msg, err := sendMessage(b.session, noticeChannel, msgContent)
		if err == nil {
			sess.mu.Lock()
			sess.VerifyMsgID = msg.ID
			sess.mu.Unlock()
		}

		for _, target := range prompts {
			b.sendRolePrompt(sessID, noticeChannel, title, target.userID, target.kind)
		}
		return
	}

	// No pending prompts, but fewer than 10 players (e.g., after a re-team when people left).
	b.tryPromoteWaitlistAndAdvance(sess)
}

func (b *Bot) sendRolePrompt(sessionID, noticeChannelID, title, userID string, kind PromptKind) {
	var promptText string
	var buttons []discordgo.MessageComponent

	switch kind {
	case PromptSpectateOrWait:
		promptText = fmt.Sprintf("**[%s]** 내전 신청 인원이 모두 모였습니다. 추가 인원으로 **관전**할지 **대기**할지 선택해주세요.", title)
		buttons = []discordgo.MessageComponent{
			discordgo.Button{Label: "관전", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("dmrole:%s:%s:spectator", sessionID, userID)},
			discordgo.Button{Label: "대기", Style: discordgo.PrimaryButton, CustomID: fmt.Sprintf("dmrole:%s:%s:waitlist", sessionID, userID)},
		}
	case PromptJoinSpecOrWait:
		promptText = fmt.Sprintf("**[%s]** 내전 신청자는 아니지만 빈자리가 생겼습니다. 내전에 **참가**하시겠습니까?", title)
		buttons = []discordgo.MessageComponent{
			discordgo.Button{Label: "참가", Style: discordgo.SuccessButton, CustomID: fmt.Sprintf("dmrole:%s:%s:player", sessionID, userID)},
			discordgo.Button{Label: "관전", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("dmrole:%s:%s:spectator", sessionID, userID)},
			discordgo.Button{Label: "대기", Style: discordgo.PrimaryButton, CustomID: fmt.Sprintf("dmrole:%s:%s:waitlist", sessionID, userID)},
		}
	case PromptJoinOrSpectateOnly:
		promptText = fmt.Sprintf("**[%s]** 내전 신청자는 아니지만 빈자리가 있습니다. **참가** 또는 **관전**을 선택해주세요. (참가자가 10명을 초과하면 팀 구성 시 남은 인원은 관전자가 됩니다.)", title)
		buttons = []discordgo.MessageComponent{
			discordgo.Button{Label: "참가", Style: discordgo.SuccessButton, CustomID: fmt.Sprintf("dmrole:%s:%s:player", sessionID, userID)},
			discordgo.Button{Label: "관전", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("dmrole:%s:%s:spectator", sessionID, userID)},
		}
	}

	row := []discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}}

	dmChannel, err := b.session.UserChannelCreate(userID)
	if err == nil {
		if _, err = sendMessage(b.session, dmChannel.ID, promptText, row...); err == nil {
			return
		}
	}

	// Fallback to the notice channel if the user blocks DMs so the session never deadlocks.
	b.logger.Warn("failed to DM user, falling back to notice channel", "user_id", userID, "error", err)
	fallback := fmt.Sprintf("<@%s> (DM 전송 실패로 안내 채널에 표시됩니다)\n%s", userID, promptText)
	if _, sendErr := sendMessage(b.session, noticeChannelID, fallback, row...); sendErr != nil {
		b.logger.Error("send fallback role prompt", "user_id", userID, "error", sendErr)
	}
}

func (b *Bot) handleDMRoleComponent(s *discordgo.Session, i *discordgo.InteractionCreate, sessionID, targetUserID, roleStr string) error {
	callerID := interactionUserID(i)
	if callerID != targetUserID {
		return respondEphemeral(s, i, "본인에게 전송된 선택 버튼만 누를 수 있습니다.")
	}

	sess := b.getSessionByID(sessionID)
	if sess == nil {
		return respondEphemeral(s, i, "이미 종료된 내전입니다.")
	}

	var role MemberRole
	var roleLabel string
	switch roleStr {
	case "player":
		role = RolePlayer
		roleLabel = "참가"
	case "spectator":
		role = RoleSpectator
		roleLabel = "관전"
	case "waitlist":
		role = RoleWaitlist
		roleLabel = "대기"
	default:
		return nil
	}

	sess.mu.Lock()
	if _, pending := sess.PendingPrompts[targetUserID]; !pending {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "이미 응답이 처리되었습니다.")
	}

	delete(sess.PendingPrompts, targetUserID)
	sess.Roles[targetUserID] = role
	if role == RolePlayer {
		sess.EverParticipated[targetUserID] = true
		delete(sess.ReplacedLeavers, targetUserID)
	}
	if role == RoleWaitlist && !slices.Contains(sess.WaitlistQueue, targetUserID) {
		sess.WaitlistQueue = append(sess.WaitlistQueue, targetUserID)
	}

	state := sess.State
	boardID := sess.BoardID
	verifyMsgID := sess.VerifyMsgID
	noticeChannel := sess.NoticeChannelID
	pendingLeft := len(sess.PendingPrompts)
	sess.mu.Unlock()

	confirm := fmt.Sprintf("<@%s> 님의 선택이 **%s**(으)로 반영되었습니다.", targetUserID, roleLabel)
	if err := respondUpdate(s, i, confirm, []discordgo.MessageComponent{}); err != nil {
		return err
	}

	if verifyMsgID != "" && state == StateVerifying {
		status := b.buildVerificationStatus(sess)
		_, _ = editMessage(s, noticeChannel, verifyMsgID, status, nil)
	}

	if state == StateManualDraft && boardID != "" {
		b.syncManualBoard(sess)
	}

	if state == StateVerifying && pendingLeft == 0 {
		b.tryPromoteWaitlistAndAdvance(sess)
	}

	return nil
}

func (b *Bot) tryPromoteWaitlistAndAdvance(sess *InhouseSession) {
	sess.mu.Lock()
	if sess.State != StateVerifying || len(sess.PendingPrompts) > 0 {
		sess.mu.Unlock()
		return
	}

	inVoice := b.getVoiceChannelMembers(sess.GuildID, sess.WaitingChannel)
	inVoiceSet := make(map[string]bool, len(inVoice))
	for _, uid := range inVoice {
		inVoiceSet[uid] = true
	}

	var promoted []string
	for len(sess.activePlayersLocked()) < gamePlayerCount && len(sess.WaitlistQueue) > 0 {
		next := sess.WaitlistQueue[0]
		sess.WaitlistQueue = sess.WaitlistQueue[1:]
		if !inVoiceSet[next] {
			continue
		}
		sess.Roles[next] = RolePlayer
		sess.EverParticipated[next] = true
		promoted = append(promoted, next)
	}

	playerCount := len(sess.activePlayersLocked())
	noticeChannel := sess.NoticeChannelID
	sess.mu.Unlock()

	if len(promoted) > 0 {
		_, _ = sendMessage(
			b.session,
			noticeChannel,
			fmt.Sprintf("인원이 부족하여 대기자 %s 님이 참가 인원으로 합류했습니다.", formatMentions(promoted)),
		)
	}

	if playerCount >= gamePlayerCount {
		b.transitionToTeamSelect(sess)
		return
	}

	_, _ = sendMessage(
		b.session,
		noticeChannel,
		fmt.Sprintf("현재 확정 참가 인원이 부족합니다 (%d/10명). 추가 인원이 대기 음성방에 합류하면 자동으로 진행됩니다.", playerCount),
	)
}

func (b *Bot) transitionToTeamSelect(sess *InhouseSession) {
	sess.mu.Lock()
	sess.State = StateTeamSelect
	players := sess.activePlayersLocked()
	spectators := sess.roundSpectatorsLocked()
	waitlist := slices.Clone(sess.WaitlistQueue)
	noticeChannel := sess.NoticeChannelID
	hostID := sess.HostID
	title := sess.Title
	sessID := sess.ID
	sess.mu.Unlock()

	content := fmt.Sprintf(
		"**[%s] 인원 확인 완료!**\n- 참가 인원 (%d명): %s\n- 관전자: %s\n- 대기자: %s\n\n주최자 <@%s> 님, 팀 구성 방식을 선택해주세요.",
		title,
		len(players),
		formatMentions(players),
		formatMentions(spectators),
		formatMentions(waitlist),
		hostID,
	)

	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					Label:    "완전 랜덤",
					Style:    discordgo.PrimaryButton,
					CustomID: "inhouse:mode:" + sessID + ":random",
				},
				discordgo.Button{
					Label:    "직접 짜기",
					Style:    discordgo.SuccessButton,
					CustomID: "inhouse:mode:" + sessID + ":manual",
				},
			},
		},
	}

	if _, err := sendMessage(b.session, noticeChannel, content, components...); err != nil {
		b.logger.Error("send team select prompt", "error", err)
	}
}

func (b *Bot) handleTeamModeComponent(s *discordgo.Session, i *discordgo.InteractionCreate, sessionID, mode string) error {
	sess := b.getSessionByID(sessionID)
	if sess == nil {
		return respondEphemeral(s, i, "이미 종료된 내전입니다.")
	}

	callerID := interactionUserID(i)
	sess.mu.Lock()
	if callerID != sess.HostID {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "주최자만 팀 구성 방식을 선택할 수 있습니다.")
	}
	if sess.State != StateTeamSelect {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "현재 팀 구성 방식을 선택할 수 있는 상태가 아닙니다.")
	}

	players := sess.activePlayersLocked()
	if len(players) < gamePlayerCount {
		sess.mu.Unlock()
		return respondEphemeral(s, i, fmt.Sprintf("참가 인원이 10명 미만입니다 (%d/10명). 인원이 채워질 때까지 기다려주세요.", len(players)))
	}

	if mode == "random" {
		shuffled := slices.Clone(players)
		rand.Shuffle(len(shuffled), func(a, b int) {
			shuffled[a], shuffled[b] = shuffled[b], shuffled[a]
		})
		sess.Team1 = slices.Clone(shuffled[:5])
		sess.Team2 = slices.Clone(shuffled[5:10])
		sess.mu.Unlock()

		disabledContent := fmt.Sprintf("**[%s]** 완전 랜덤 팀 구성을 선택했습니다. 경기를 시작합니다!", sess.Title)
		if err := respondUpdate(s, i, disabledContent, []discordgo.MessageComponent{}); err != nil {
			b.logger.Error("update random mode message", "error", err)
		}

		if err := b.startMatch(sess); err != nil {
			_, _ = sendMessage(s, sess.NoticeChannelID, fmt.Sprintf("경기 시작 중 오류가 발생했습니다: %v", err))
		}
		return nil
	}

	if mode != "manual" {
		sess.mu.Unlock()
		return nil
	}

	sess.State = StateManualDraft
	guildID := sess.GuildID
	title := sess.Title
	noticeChannel := sess.NoticeChannelID
	sess.mu.Unlock()

	hostName := interactionDisplayName(i)
	members := make([]web.Member, len(players))
	for idx, uid := range players {
		members[idx] = web.Member{
			ID:   uid,
			Name: b.resolveDisplayName(guildID, uid),
		}
	}

	boardID, publicURL, hostURL, err := b.web.CreateTeamBoard(web.TeamBoardRequest{
		Title:    title,
		HostName: hostName,
		Members:  members,
		OnStart: func(_ context.Context, assignment web.TeamAssignment) error {
			return b.handleManualBoardStart(sess, assignment)
		},
	})
	if err != nil {
		sess.mu.Lock()
		sess.State = StateTeamSelect
		sess.mu.Unlock()
		return fmt.Errorf("create team board: %w", err)
	}

	sess.mu.Lock()
	sess.BoardID = boardID
	sess.mu.Unlock()

	// Disable buttons on the team-selection prompt message first.
	if i.Message != nil {
		doneText := fmt.Sprintf("**[%s]** 직접 팀 짜기를 선택했습니다.", title)
		_, _ = editMessage(s, i.ChannelID, i.Message.ID, doneText, &[]discordgo.MessageComponent{})
	}

	// Post public view-only link in the notice channel for everyone to watch live.
	publicBtn := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{Label: "팀 구성 실시간 보기 (관전용)", Style: discordgo.LinkButton, URL: publicURL},
			},
		},
	}
	_, err = sendMessage(
		s,
		noticeChannel,
		fmt.Sprintf("**[%s] 직접 팀 구성이 진행 중입니다!**\n누구나 아래 링크에서 주최자가 팀을 짜는 과정을 실시간으로 볼 수 있습니다\n%s", title, publicURL),
		publicBtn...,
	)
	if err != nil {
		b.logger.Error("post public team board link", "error", err)
	}

	// Send editor link ephemerally ONLY to the host.
	hostBtn := discordgo.ActionsRow{
		Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "팀 구성 편집하기 (주최자 전용)", Style: discordgo.LinkButton, URL: hostURL},
		},
	}
	return respondEphemeral(
		s,
		i,
		fmt.Sprintf("아래 **주최자 전용** 링크에서 팀을 구성하고 시작 버튼을 누르세요 (다른 사람과 공유하지 마세요):\n%s", hostURL),
		hostBtn,
	)
}

func (b *Bot) handleManualBoardStart(sess *InhouseSession, assignment web.TeamAssignment) error {
	sess.mu.Lock()
	if sess.State != StateManualDraft {
		sess.mu.Unlock()
		return fmt.Errorf("현재 팀 구성 단계가 아닙니다")
	}
	sess.Team1 = slices.Clone(assignment.Team1)
	sess.Team2 = slices.Clone(assignment.Team2)
	sess.BoardID = ""
	sess.mu.Unlock()

	return b.startMatch(sess)
}

func (b *Bot) startMatch(sess *InhouseSession) error {
	sess.mu.Lock()
	guildID := sess.GuildID
	waitingID := sess.WaitingChannel
	noticeChannel := sess.NoticeChannelID
	team1 := slices.Clone(sess.Team1)
	team2 := slices.Clone(sess.Team2)
	title := sess.Title
	sessID := sess.ID
	hostID := sess.HostID
	sess.mu.Unlock()

	parentID := ""
	if ch, err := b.session.State.Channel(waitingID); err == nil && ch != nil {
		parentID = ch.ParentID
	} else if ch, err := b.session.Channel(waitingID); err == nil && ch != nil {
		parentID = ch.ParentID
	}

	ch1, err := b.session.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:     "내전 1팀",
		Type:     discordgo.ChannelTypeGuildVoice,
		ParentID: parentID,
	})
	if err != nil {
		return fmt.Errorf("create team 1 voice channel: %w", err)
	}

	ch2, err := b.session.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:     "내전 2팀",
		Type:     discordgo.ChannelTypeGuildVoice,
		ParentID: parentID,
	})
	if err != nil {
		_, _ = b.session.ChannelDelete(ch1.ID)
		return fmt.Errorf("create team 2 voice channel: %w", err)
	}

	sess.mu.Lock()
	sess.Team1ChannelID = ch1.ID
	sess.Team2ChannelID = ch2.ID
	sess.State = StateInGame
	sess.Round++
	round := sess.Round
	score1 := sess.Team1Score
	score2 := sess.Team2Score
	spectators := sess.roundSpectatorsLocked()
	waitlist := slices.Clone(sess.WaitlistQueue)
	sess.mu.Unlock()

	for _, uid := range team1 {
		if err := b.session.GuildMemberMove(guildID, uid, &ch1.ID); err != nil {
			b.logger.Warn("move team 1 player", "user_id", uid, "error", err)
		}
	}
	for _, uid := range team2 {
		if err := b.session.GuildMemberMove(guildID, uid, &ch2.ID); err != nil {
			b.logger.Warn("move team 2 player", "user_id", uid, "error", err)
		}
	}

	content := fmt.Sprintf(
		"**[%s] %d라운드 경기 시작!** (현재 스코어: 1팀 %d : %d 2팀)\n"+
			"- **1팀** (%s): %s\n"+
			"- **2팀** (%s): %s\n"+
			"- 관전자: %s\n"+
			"- 대기자: %s\n\n"+
			"관전자/대기자는 양 팀 음성 채널을 자유롭게 이동할 수 있으며, 플레이어는 상대 팀 채널로 이동할 수 없습니다.\n"+
			"주최자 <@%s> 님은 경기가 끝나면 아래 버튼을 눌러주세요.",
		title, round, score1, score2,
		mentionChannel(ch1.ID), formatMentions(team1),
		mentionChannel(ch2.ID), formatMentions(team2),
		formatMentions(spectators),
		formatMentions(waitlist),
		hostID,
	)

	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					Label:    "경기 종료",
					Style:    discordgo.DangerButton,
					CustomID: "inhouse:end:" + sessID,
				},
			},
		},
	}

	_, err = sendMessage(b.session, noticeChannel, content, components...)
	return err
}

func (b *Bot) handleGameEndComponent(s *discordgo.Session, i *discordgo.InteractionCreate, sessionID string) error {
	sess := b.getSessionByID(sessionID)
	if sess == nil {
		return respondEphemeral(s, i, "이미 종료된 내전입니다.")
	}

	callerID := interactionUserID(i)
	sess.mu.Lock()
	if callerID != sess.HostID {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "주최자만 경기를 종료할 수 있습니다.")
	}
	if sess.State != StateInGame {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "진행 중인 경기가 아닙니다.")
	}

	sess.State = StateSelectWinner
	guildID := sess.GuildID
	waitingID := sess.WaitingChannel
	ch1ID := sess.Team1ChannelID
	ch2ID := sess.Team2ChannelID
	sess.Team1ChannelID = ""
	sess.Team2ChannelID = ""
	noticeChannel := sess.NoticeChannelID
	title := sess.Title
	round := sess.Round
	hostID := sess.HostID
	sess.mu.Unlock()

	if err := respondUpdate(s, i, fmt.Sprintf("**[%s] %d라운드 경기가 종료되었습니다.** 모든 인원을 대기방으로 이동합니다.", title, round), []discordgo.MessageComponent{}); err != nil {
		b.logger.Error("update game end message", "error", err)
	}

	// Move everyone (players, spectators, waitlisters) from both team channels back to waiting room.
	for _, chID := range []string{ch1ID, ch2ID} {
		if chID == "" {
			continue
		}
		for _, uid := range b.getVoiceChannelMembers(guildID, chID) {
			if err := s.GuildMemberMove(guildID, uid, &waitingID); err != nil {
				b.logger.Warn("move member back to waiting channel", "user_id", uid, "error", err)
			}
		}
		if _, err := s.ChannelDelete(chID); err != nil {
			b.logger.Warn("delete team voice channel", "channel_id", chID, "error", err)
		}
	}

	winnerPrompt := fmt.Sprintf("**[%s] %d라운드 승리 팀을 선택해주세요.** (<@%s>)", title, round, hostID)
	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{Label: "1팀 승리", Style: discordgo.PrimaryButton, CustomID: "inhouse:win:" + sessionID + ":1"},
				discordgo.Button{Label: "2팀 승리", Style: discordgo.SuccessButton, CustomID: "inhouse:win:" + sessionID + ":2"},
			},
		},
	}

	_, err := sendMessage(s, noticeChannel, winnerPrompt, components...)
	return err
}

func (b *Bot) handleWinnerComponent(s *discordgo.Session, i *discordgo.InteractionCreate, sessionID, winnerStr string) error {
	sess := b.getSessionByID(sessionID)
	if sess == nil {
		return respondEphemeral(s, i, "이미 종료된 내전입니다.")
	}

	callerID := interactionUserID(i)
	sess.mu.Lock()
	if callerID != sess.HostID {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "주최자만 승리 팀을 기록할 수 있습니다.")
	}
	if sess.State != StateSelectWinner {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "승리 팀을 선택하는 단계가 아닙니다.")
	}

	var winners, losers []string
	var winLabel, loseLabel string
	if winnerStr == "1" {
		sess.Team1Score++
		winners, losers = slices.Clone(sess.Team1), slices.Clone(sess.Team2)
		winLabel, loseLabel = "1팀", "2팀"
	} else {
		sess.Team2Score++
		winners, losers = slices.Clone(sess.Team2), slices.Clone(sess.Team1)
		winLabel, loseLabel = "2팀", "1팀"
	}

	for _, uid := range winners {
		st := sess.ensureStatLocked(uid)
		st.Wins++
	}
	for _, uid := range losers {
		st := sess.ensureStatLocked(uid)
		st.Losses++
	}

	sess.State = StatePostGame
	title := sess.Title
	round := sess.Round
	score1 := sess.Team1Score
	score2 := sess.Team2Score
	standings := sess.formatStandingsLocked()
	noticeChannel := sess.NoticeChannelID
	hostID := sess.HostID
	sess.mu.Unlock()

	recordMsg := fmt.Sprintf(
		"**[%s] %d라운드 경기 결과: %s 승리!** (팀 스코어 1팀 %d : %d 2팀)\n"+
			"- 승리 (%s): %s\n"+
			"- 패배 (%s): %s\n\n"+
			"**누적 개인 전적**\n%s",
		title, round, winLabel, score1, score2,
		winLabel, formatMentions(winners),
		loseLabel, formatMentions(losers),
		standings,
	)

	if err := respondUpdate(s, i, recordMsg, []discordgo.MessageComponent{}); err != nil {
		b.logger.Error("update winner record message", "error", err)
	}

	nextPrompt := fmt.Sprintf("주최자 <@%s> 님, 다음 진행 방식을 선택해주세요.", hostID)
	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{Label: "이대로 한판 더", Style: discordgo.SuccessButton, CustomID: "inhouse:post:" + sessionID + ":rematch"},
				discordgo.Button{Label: "팀 다시 짜기 (점수 유지)", Style: discordgo.PrimaryButton, CustomID: "inhouse:post:" + sessionID + ":reteam_keep"},
				discordgo.Button{Label: "팀 다시 짜기 (점수 초기화)", Style: discordgo.SecondaryButton, CustomID: "inhouse:post:" + sessionID + ":reteam_reset"},
				discordgo.Button{Label: "내전 끝내기", Style: discordgo.DangerButton, CustomID: "inhouse:post:" + sessionID + ":finish"},
			},
		},
	}

	_, err := sendMessage(s, noticeChannel, nextPrompt, components...)
	return err
}

func (b *Bot) handlePostGameComponent(s *discordgo.Session, i *discordgo.InteractionCreate, sessionID, action string) error {
	sess := b.getSessionByID(sessionID)
	if sess == nil {
		return respondEphemeral(s, i, "이미 종료된 내전입니다.")
	}

	callerID := interactionUserID(i)
	sess.mu.Lock()
	if callerID != sess.HostID {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "주최자만 선택할 수 있습니다.")
	}
	if sess.State != StatePostGame {
		sess.mu.Unlock()
		return respondEphemeral(s, i, "현재 다음 진행 방식을 선택할 수 있는 상태가 아닙니다.")
	}

	guildID := sess.GuildID
	waitingID := sess.WaitingChannel
	title := sess.Title
	sess.mu.Unlock()

	switch action {
	case "rematch":
		inVoice := b.getVoiceChannelMembers(guildID, waitingID)
		inVoiceSet := make(map[string]bool, len(inVoice))
		for _, uid := range inVoice {
			inVoiceSet[uid] = true
		}

		sess.mu.Lock()
		team1 := slices.Clone(sess.Team1)
		team2 := slices.Clone(sess.Team2)
		sess.mu.Unlock()

		if len(team1) != 5 || len(team2) != 5 {
			return respondEphemeral(s, i, "기존 팀 인원이 5:5가 아닙니다. 팀 다시 짜기를 선택해주세요.")
		}
		var missing []string
		for _, uid := range append(slices.Clone(team1), team2...) {
			if !inVoiceSet[uid] {
				missing = append(missing, uid)
			}
		}
		if len(missing) > 0 {
			return respondEphemeral(s, i, fmt.Sprintf("대기 음성방에 없는 플레이어가 있어 바로 시작할 수 없습니다: %s", formatMentions(missing)))
		}

		if err := respondUpdate(s, i, fmt.Sprintf("**[%s]** 기존 팀으로 한 판 더 진행합니다!", title), []discordgo.MessageComponent{}); err != nil {
			b.logger.Error("update rematch message", "error", err)
		}
		if err := b.startMatch(sess); err != nil {
			_, _ = sendMessage(s, sess.NoticeChannelID, fmt.Sprintf("경기 시작 중 오류가 발생했습니다: %v", err))
		}
		return nil

	case "reteam_keep", "reteam_reset":
		inVoice := b.getVoiceChannelMembers(guildID, waitingID)
		if len(inVoice) < gamePlayerCount {
			return respondEphemeral(s, i, fmt.Sprintf("대기 음성방에 최소 10명이 모여야 팀을 다시 짤 수 있습니다. (현재 %d명)", len(inVoice)))
		}

		sess.mu.Lock()
		sess.Team1 = nil
		sess.Team2 = nil
		sess.Team1Score = 0
		sess.Team2Score = 0
		label := "점수 유지"
		if action == "reteam_reset" {
			sess.Stats = make(map[string]*PlayerStat)
			sess.Round = 0
			label = "점수 초기화"
		}
		sess.mu.Unlock()

		if err := respondUpdate(s, i, fmt.Sprintf("**[%s]** 팀을 다시 구성합니다 (%s). 인원을 확인합니다.", title, label), []discordgo.MessageComponent{}); err != nil {
			b.logger.Error("update reteam message", "error", err)
		}

		b.runVerification(sess, inVoice)
		return nil

	case "finish":
		return b.finishSession(s, i, sess)
	default:
		return nil
	}
}

func (b *Bot) finishSession(s *discordgo.Session, i *discordgo.InteractionCreate, sess *InhouseSession) error {
	sess.mu.Lock()
	for _, abs := range sess.Absences {
		if abs.Timer != nil {
			abs.Timer.Stop()
		}
		abs.Done = true
	}
	sess.Absences = make(map[string]*AbsenceTracker)
	boardID := sess.BoardID
	ch1ID := sess.Team1ChannelID
	ch2ID := sess.Team2ChannelID
	title := sess.Title
	rounds := sess.Round
	standings := sess.formatStandingsLocked()
	resID := sess.ReservationID
	guildID := sess.GuildID
	sess.mu.Unlock()

	if boardID != "" {
		b.web.CloseTeamBoard(boardID)
	}
	if ch1ID != "" {
		_, _ = s.ChannelDelete(ch1ID)
	}
	if ch2ID != "" {
		_, _ = s.ChannelDelete(ch2ID)
	}

	b.sessionsMu.Lock()
	if cur, ok := b.sessions[guildID]; ok && cur.ID == sess.ID {
		delete(b.sessions, guildID)
	}
	b.sessionsMu.Unlock()

	if err := b.store.SetReservationStatus(resID, store.StatusFinished); err != nil {
		b.logger.Error("mark reservation finished", "error", err)
	}
	if res, ok := b.store.GetReservation(resID); ok && res.ChannelID != "" && res.MessageID != "" {
		content, components := buildReservationMessage(res, true)
		_, _ = editMessage(s, res.ChannelID, res.MessageID, content, &components)
	}

	summary := fmt.Sprintf("**[%s] 내전이 종료되었습니다!** (총 %d라운드)\n\n**최종 개인 전적**\n%s", title, rounds, standings)
	return respondUpdate(s, i, summary, []discordgo.MessageComponent{})
}

func (b *Bot) syncManualBoard(sess *InhouseSession) {
	sess.mu.Lock()
	boardID := sess.BoardID
	if sess.State != StateManualDraft || boardID == "" {
		sess.mu.Unlock()
		return
	}
	guildID := sess.GuildID
	players := sess.activePlayersLocked()
	sess.mu.Unlock()

	members := make([]web.Member, len(players))
	for idx, uid := range players {
		members[idx] = web.Member{
			ID:   uid,
			Name: b.resolveDisplayName(guildID, uid),
		}
	}
	b.web.SyncTeamBoardMembers(boardID, members)
}

func (b *Bot) buildVerificationStatus(sess *InhouseSession) string {
	sess.mu.Lock()
	defer sess.mu.Unlock()

	players := sess.activePlayersLocked()
	spectators := sess.roundSpectatorsLocked()
	waitlist := slices.Clone(sess.WaitlistQueue)
	pending := make([]string, 0, len(sess.PendingPrompts))
	for uid := range sess.PendingPrompts {
		pending = append(pending, uid)
	}
	sort.Strings(pending)

	return fmt.Sprintf(
		"**[%s] 인원 참여 여부 확인 중...**\n- 확정 참가자 (%d명): %s\n- 응답 대기 중 (%d명): %s\n- 관전자: %s\n- 대기자: %s",
		sess.Title,
		len(players), formatMentions(players),
		len(pending), formatMentions(pending),
		formatMentions(spectators),
		formatMentions(waitlist),
	)
}

func (b *Bot) getSessionByGuild(guildID string) *InhouseSession {
	b.sessionsMu.RLock()
	defer b.sessionsMu.RUnlock()
	return b.sessions[guildID]
}

func (b *Bot) getSessionByID(sessionID string) *InhouseSession {
	b.sessionsMu.RLock()
	defer b.sessionsMu.RUnlock()
	for _, sess := range b.sessions {
		if sess.ID == sessionID {
			return sess
		}
	}
	return nil
}

func (sess *InhouseSession) activePlayersLocked() []string {
	return sess.roleMembersLocked(RolePlayer)
}

func (sess *InhouseSession) roleMembersLocked(role MemberRole) []string {
	var out []string
	for uid, r := range sess.Roles {
		if r == role {
			out = append(out, uid)
		}
	}
	sort.Strings(out)
	return out
}

func (sess *InhouseSession) roundSpectatorsLocked() []string {
	specs := sess.roleMembersLocked(RoleSpectator)
	for _, uid := range sess.activePlayersLocked() {
		if !slices.Contains(sess.Team1, uid) && !slices.Contains(sess.Team2, uid) {
			specs = append(specs, uid)
		}
	}
	sort.Strings(specs)
	return specs
}

func (sess *InhouseSession) ensureStatLocked(userID string) *PlayerStat {
	st, ok := sess.Stats[userID]
	if !ok {
		st = &PlayerStat{}
		sess.Stats[userID] = st
	}
	return st
}

func (sess *InhouseSession) formatStandingsLocked() string {
	if len(sess.Stats) == 0 {
		return "기록 없음"
	}

	type row struct {
		uid    string
		wins   int
		losses int
	}
	rows := make([]row, 0, len(sess.Stats))
	for uid, st := range sess.Stats {
		rows = append(rows, row{uid: uid, wins: st.Wins, losses: st.Losses})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].wins != rows[j].wins {
			return rows[i].wins > rows[j].wins
		}
		if rows[i].losses != rows[j].losses {
			return rows[i].losses < rows[j].losses
		}
		return rows[i].uid < rows[j].uid
	})

	lines := make([]string, len(rows))
	for idx, r := range rows {
		lines[idx] = fmt.Sprintf("%d. <@%s> — %d승 %d패", idx+1, r.uid, r.wins, r.losses)
	}
	return strings.Join(lines, "\n")
}

func difference(base, remove []string) []string {
	rem := make(map[string]bool, len(remove))
	for _, id := range remove {
		rem[id] = true
	}
	var out []string
	for _, id := range base {
		if !rem[id] {
			out = append(out, id)
		}
	}
	return out
}

func filterPresent(list []string, present map[string]bool) []string {
	out := make([]string, 0, len(list))
	for _, id := range list {
		if present[id] {
			out = append(out, id)
		}
	}
	return out
}
