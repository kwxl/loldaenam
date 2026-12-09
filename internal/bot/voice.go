package bot

import (
	"fmt"
	"slices"
	"time"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) onVoiceStateUpdate(s *discordgo.Session, vs *discordgo.VoiceStateUpdate) {
	if vs.GuildID == "" || vs.UserID == "" {
		return
	}
	if vs.Member != nil && vs.Member.User != nil && vs.Member.User.Bot {
		return
	}

	sess := b.getSessionByGuild(vs.GuildID)
	if sess == nil {
		return
	}

	beforeCh := ""
	if vs.BeforeUpdate != nil {
		beforeCh = vs.BeforeUpdate.ChannelID
	}
	afterCh := vs.ChannelID
	if beforeCh == afterCh {
		return
	}

	b.handleSessionVoiceChange(s, sess, vs.UserID, beforeCh, afterCh)
}

func (b *Bot) handleSessionVoiceChange(s *discordgo.Session, sess *InhouseSession, userID, beforeCh, afterCh string) {
	sess.mu.Lock()
	state := sess.State
	waitingCh := sess.WaitingChannel
	team1Ch := sess.Team1ChannelID
	team2Ch := sess.Team2ChannelID
	inTeam1 := slices.Contains(sess.Team1, userID)
	inTeam2 := slices.Contains(sess.Team2, userID)
	role := sess.Roles[userID]
	sess.mu.Unlock()

	// Enforce team voice channel separation during active games (spectators & waitlisters move freely).
	if state == StateInGame {
		if inTeam1 && afterCh == team2Ch && team1Ch != "" {
			if err := s.GuildMemberMove(sess.GuildID, userID, &team1Ch); err != nil {
				b.logger.Warn("bounce team1 player back", "user_id", userID, "error", err)
			}
			return
		}
		if inTeam2 && afterCh == team1Ch && team2Ch != "" {
			if err := s.GuildMemberMove(sess.GuildID, userID, &team2Ch); err != nil {
				b.logger.Warn("bounce team2 player back", "user_id", userID, "error", err)
			}
			return
		}
	}

	// Detect returning players who had an active 3-minute leave timer.
	if afterCh != "" && isSessionVoiceChannel(afterCh, state, waitingCh, team1Ch, team2Ch) {
		if b.handlePlayerReturn(s, sess, userID, afterCh) {
			return
		}
	}

	// Detect players leaving the active session voice channels.
	wasInSession := isSessionVoiceChannel(beforeCh, state, waitingCh, team1Ch, team2Ch)
	isInSession := isSessionVoiceChannel(afterCh, state, waitingCh, team1Ch, team2Ch)

	if wasInSession && !isInSession {
		b.handleMemberLeaveSession(sess, userID, role)
		return
	}

	// Detect someone entering the waiting voice channel during an active session.
	if afterCh == waitingCh && !wasInSession {
		b.handleUserJoinWaiting(sess, userID)
	}
}

func isSessionVoiceChannel(chID string, state SessionState, waitingCh, team1Ch, team2Ch string) bool {
	if chID == "" {
		return false
	}
	if chID == waitingCh {
		return true
	}
	if state == StateInGame && (chID == team1Ch || chID == team2Ch) {
		return true
	}
	return false
}

func (b *Bot) handlePlayerReturn(s *discordgo.Session, sess *InhouseSession, userID, currentCh string) bool {
	sess.mu.Lock()
	abs, ok := sess.Absences[userID]
	if !ok || abs.Done {
		sess.mu.Unlock()
		return false
	}

	abs.Done = true
	if abs.Timer != nil {
		abs.Timer.Stop()
	}
	delete(sess.Absences, userID)

	msgID := abs.MessageID
	noticeCh := sess.NoticeChannelID
	state := sess.State
	guildID := sess.GuildID
	team1Ch := sess.Team1ChannelID
	team2Ch := sess.Team2ChannelID
	inTeam1 := slices.Contains(sess.Team1, userID)
	inTeam2 := slices.Contains(sess.Team2, userID)
	sess.mu.Unlock()

	if msgID != "" {
		content := fmt.Sprintf("<@%s> 님이 음성 채널에 복귀하여 3분 대기를 취소했습니다.", userID)
		_, _ = editMessage(s, noticeCh, msgID, content, &[]discordgo.MessageComponent{})
	}

	if state == StateInGame {
		if inTeam1 && team1Ch != "" && currentCh != team1Ch {
			_ = s.GuildMemberMove(guildID, userID, &team1Ch)
		} else if inTeam2 && team2Ch != "" && currentCh != team2Ch {
			_ = s.GuildMemberMove(guildID, userID, &team2Ch)
		}
	}

	return true
}

func (b *Bot) handleMemberLeaveSession(sess *InhouseSession, userID string, role MemberRole) {
	switch role {
	case RolePlayer:
		b.startLeaveGracePeriod(sess, userID)
	case RolePending:
		sess.mu.Lock()
		delete(sess.PendingPrompts, userID)
		sess.Roles[userID] = RoleNone
		state := sess.State
		pendingLeft := len(sess.PendingPrompts)
		verifyMsgID := sess.VerifyMsgID
		noticeCh := sess.NoticeChannelID
		sess.mu.Unlock()

		if verifyMsgID != "" && state == StateVerifying {
			_, _ = editMessage(b.session, noticeCh, verifyMsgID, b.buildVerificationStatus(sess), nil)
		}
		if state == StateVerifying && pendingLeft == 0 {
			b.tryPromoteWaitlistAndAdvance(sess)
		}
	case RoleWaitlist:
		sess.mu.Lock()
		sess.Roles[userID] = RoleNone
		if idx := slices.Index(sess.WaitlistQueue, userID); idx >= 0 {
			sess.WaitlistQueue = slices.Delete(sess.WaitlistQueue, idx, idx+1)
		}
		sess.mu.Unlock()
	case RoleSpectator:
		sess.mu.Lock()
		sess.Roles[userID] = RoleNone
		sess.mu.Unlock()
	}
}

func (b *Bot) startLeaveGracePeriod(sess *InhouseSession, userID string) {
	sess.mu.Lock()
	if existing, ok := sess.Absences[userID]; ok && !existing.Done {
		sess.mu.Unlock()
		return
	}

	abs := &AbsenceTracker{UserID: userID}
	sess.Absences[userID] = abs
	noticeCh := sess.NoticeChannelID
	sessID := sess.ID
	sess.mu.Unlock()

	content := fmt.Sprintf(
		"⚠️ <@%s> 님이 음성 채널을 이탈했습니다. **3분간 복귀를 대기**하며, 미복귀 시 대기 인원으로 대체됩니다.",
		userID,
	)
	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					Label:    "대기 스킵 (관리자)",
					Style:    discordgo.DangerButton,
					CustomID: fmt.Sprintf("inhouse:skip:%s:%s", sessID, userID),
				},
			},
		},
	}

	msg, err := sendMessage(b.session, noticeCh, content, components...)
	if err != nil {
		b.logger.Error("send leave grace notice", "user_id", userID, "error", err)
	}

	sess.mu.Lock()
	if abs.Done {
		sess.mu.Unlock()
		return
	}
	if msg != nil {
		abs.MessageID = msg.ID
	}
	abs.Timer = time.AfterFunc(leaveGraceDuration, func() {
		b.finalizePlayerAbsence(sess, userID, false)
	})
	sess.mu.Unlock()
}

func (b *Bot) handleSkipLeaveComponent(s *discordgo.Session, i *discordgo.InteractionCreate, sessionID, userID string) error {
	if !isAdmin(i) {
		return respondEphemeral(s, i, "관리자만 3분 대기를 스킵할 수 있습니다.")
	}

	sess := b.getSessionByID(sessionID)
	if sess == nil {
		return respondEphemeral(s, i, "이미 종료된 내전입니다.")
	}

	if err := respondEphemeral(s, i, fmt.Sprintf("<@%s> 님의 3분 대기를 스킵하고 즉시 대체 처리합니다.", userID)); err != nil {
		b.logger.Error("respond skip leave", "error", err)
	}

	b.finalizePlayerAbsence(sess, userID, true)
	return nil
}

func (b *Bot) finalizePlayerAbsence(sess *InhouseSession, userID string, skipped bool) {
	sess.mu.Lock()
	abs, ok := sess.Absences[userID]
	if !ok || abs.Done {
		sess.mu.Unlock()
		return
	}
	abs.Done = true
	if abs.Timer != nil {
		abs.Timer.Stop()
	}
	delete(sess.Absences, userID)

	msgID := abs.MessageID
	noticeCh := sess.NoticeChannelID
	guildID := sess.GuildID
	waitingCh := sess.WaitingChannel
	team1Ch := sess.Team1ChannelID
	team2Ch := sess.Team2ChannelID
	state := sess.State

	sess.Roles[userID] = RoleNone
	sess.ReplacedLeavers[userID] = true

	// Find first waitlister currently connected to any session voice channel.
	presentSet := make(map[string]bool)
	for _, uid := range b.getVoiceChannelMembers(guildID, waitingCh) {
		presentSet[uid] = true
	}
	if state == StateInGame {
		for _, uid := range b.getVoiceChannelMembers(guildID, team1Ch) {
			presentSet[uid] = true
		}
		for _, uid := range b.getVoiceChannelMembers(guildID, team2Ch) {
			presentSet[uid] = true
		}
	}

	replacement := ""
	for len(sess.WaitlistQueue) > 0 {
		candidate := sess.WaitlistQueue[0]
		sess.WaitlistQueue = sess.WaitlistQueue[1:]
		if presentSet[candidate] {
			replacement = candidate
			break
		}
	}

	targetMoveCh := ""
	if replacement != "" {
		sess.Roles[replacement] = RolePlayer
		sess.EverParticipated[replacement] = true

		if idx := slices.Index(sess.Team1, userID); idx >= 0 {
			sess.Team1[idx] = replacement
			if state == StateInGame {
				targetMoveCh = team1Ch
			}
		} else if idx := slices.Index(sess.Team2, userID); idx >= 0 {
			sess.Team2[idx] = replacement
			if state == StateInGame {
				targetMoveCh = team2Ch
			}
		}
	} else {
		if idx := slices.Index(sess.Team1, userID); idx >= 0 {
			sess.Team1 = slices.Delete(sess.Team1, idx, idx+1)
		}
		if idx := slices.Index(sess.Team2, userID); idx >= 0 {
			sess.Team2 = slices.Delete(sess.Team2, idx, idx+1)
		}
	}

	remainingPlayers := len(sess.activePlayersLocked())
	sess.mu.Unlock()

	reason := "3분 대기 시간 만료"
	if skipped {
		reason = "관리자 스킵"
	}

	var resultText string
	if replacement != "" {
		resultText = fmt.Sprintf("🔄 <@%s> 님이 미복귀하여(%s) 대기자 <@%s> 님으로 대체되었습니다.", userID, reason, replacement)
		if targetMoveCh != "" {
			if err := b.session.GuildMemberMove(guildID, replacement, &targetMoveCh); err != nil {
				b.logger.Warn("move replacement to team channel", "user_id", replacement, "error", err)
			}
		}
	} else {
		resultText = fmt.Sprintf("⚠️ <@%s> 님이 미복귀하여 제외되었으나(%s) 대기 인원이 없습니다. (현재 참가자 %d명)", userID, reason, remainingPlayers)
	}

	if msgID != "" {
		_, _ = editMessage(b.session, noticeCh, msgID, resultText, &[]discordgo.MessageComponent{})
	} else {
		_, _ = sendMessage(b.session, noticeCh, resultText)
	}

	if state == StateManualDraft {
		b.syncManualBoard(sess)
	}
}

func (b *Bot) handleUserJoinWaiting(sess *InhouseSession, userID string) {
	sess.mu.Lock()
	if role := sess.Roles[userID]; role != RoleNone {
		sess.mu.Unlock()
		return
	}

	activeCount := len(sess.activePlayersLocked())
	wasLeaver := sess.ReplacedLeavers[userID] || sess.EverParticipated[userID]
	wasApplicant := sess.Applicants[userID]
	noticeCh := sess.NoticeChannelID
	sessID := sess.ID
	title := sess.Title
	state := sess.State

	switch {
	case wasLeaver:
		if activeCount < gamePlayerCount {
			sess.Roles[userID] = RolePlayer
			delete(sess.ReplacedLeavers, userID)
			sess.mu.Unlock()
			_, _ = sendMessage(b.session, noticeCh, fmt.Sprintf("이탈했던 참가자 <@%s> 님이 다시 합류하여 참가 인원으로 복귀했습니다.", userID))
			b.onDynamicPlayerAdded(sess, state)
			return
		}
		sess.Roles[userID] = RolePending
		sess.PendingPrompts[userID] = PromptSpectateOrWait
		sess.mu.Unlock()
		b.sendRolePrompt(sessID, noticeCh, title, userID, PromptSpectateOrWait)
		return

	case wasApplicant:
		if activeCount < gamePlayerCount {
			sess.Roles[userID] = RolePlayer
			sess.EverParticipated[userID] = true
			sess.mu.Unlock()
			_, _ = sendMessage(b.session, noticeCh, fmt.Sprintf("늦게 합류한 내전 신청자 <@%s> 님이 참가 인원에 추가되었습니다.", userID))
			b.onDynamicPlayerAdded(sess, state)
			return
		}
		sess.Roles[userID] = RolePending
		sess.PendingPrompts[userID] = PromptSpectateOrWait
		sess.mu.Unlock()
		b.sendRolePrompt(sessID, noticeCh, title, userID, PromptSpectateOrWait)
		return

	default:
		kind := PromptSpectateOrWait
		if activeCount < gamePlayerCount {
			kind = PromptJoinSpecOrWait
		}
		sess.Roles[userID] = RolePending
		sess.PendingPrompts[userID] = kind
		sess.mu.Unlock()
		b.sendRolePrompt(sessID, noticeCh, title, userID, kind)
	}
}

func (b *Bot) onDynamicPlayerAdded(sess *InhouseSession, state SessionState) {
	if state == StateManualDraft {
		b.syncManualBoard(sess)
	}
	if state == StateVerifying {
		b.tryPromoteWaitlistAndAdvance(sess)
	}
}
