package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/kwxl/loldaenam/internal/store"
	"github.com/kwxl/loldaenam/internal/web"
)

func (b *Bot) handleReserveSubcommand(s *discordgo.Session, i *discordgo.InteractionCreate) error {
	if i.GuildID == "" {
		return respondEphemeral(s, i, "서버 채널에서만 사용할 수 있습니다.")
	}

	setting := b.store.GetGuildSetting(i.GuildID)
	if setting.NoticeChannelID == "" || setting.WaitingVoiceChannelID == "" {
		return respondEphemeral(s, i, "먼저 관리자가 `/설정`으로 안내 채널과 대기 음성방을 설정해야 합니다.")
	}

	userID := interactionUserID(i)
	if existing, ok := b.store.GetHostActiveReservation(i.GuildID, userID); ok {
		return respondEphemeral(s, i, fmt.Sprintf("이미 진행 중이거나 예약된 내전(**%s**, %s)이 있습니다. 한 사람당 하나의 내전만 예약할 수 있습니다.", existing.Title, existing.ScheduledAt))
	}

	hostName := interactionDisplayName(i)
	url, err := b.web.CreateReservationToken(web.ReservationTokenRequest{
		GuildID:  i.GuildID,
		HostID:   userID,
		HostName: hostName,
		OnSubmit: b.handleReservationSubmit,
	})
	if err != nil {
		return fmt.Errorf("create reservation token: %w", err)
	}

	linkBtn := discordgo.ActionsRow{
		Components: []discordgo.MessageComponent{
			discordgo.Button{
				Label: "내전 예약 페이지 열기",
				Style: discordgo.LinkButton,
				URL:   url,
			},
		},
	}

	return respondEphemeral(
		s,
		i,
		fmt.Sprintf("아래 일회용 링크에서 내전을 예약하세요 (15분간 1회 유효):\n%s", url),
		linkBtn,
	)
}

func (b *Bot) handleReservationSubmit(_ context.Context, sub web.ReservationSubmission) error {
	setting := b.store.GetGuildSetting(sub.GuildID)
	if setting.NoticeChannelID == "" || setting.WaitingVoiceChannelID == "" {
		return errors.New("서버 설정(안내 채널/대기 음성방)이 완료되지 않았습니다")
	}

	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return fmt.Errorf("generate reservation id: %w", err)
	}

	res := &store.Reservation{
		ID:           hex.EncodeToString(idBytes),
		GuildID:      sub.GuildID,
		HostID:       sub.HostID,
		Title:        sub.Title,
		ScheduledAt:  sub.ScheduledAt,
		Participants: []string{sub.HostID},
		Status:       store.StatusOpen,
		CreatedAt:    time.Now(),
	}

	if err := b.store.CreateReservation(res); err != nil {
		if errors.Is(err, store.ErrHostHasActiveReservation) {
			return errors.New("이미 예약된 내전이 있습니다. 한 사람당 하나의 내전만 예약할 수 있습니다")
		}
		return err
	}

	content, components := buildReservationMessage(res, false)
	msg, err := sendMessage(b.session, setting.NoticeChannelID, content, components...)
	if err != nil {
		_ = b.store.SetReservationStatus(res.ID, store.StatusFinished)
		return fmt.Errorf("안내 채널 메시지 전송 실패: %w", err)
	}

	if err := b.store.UpdateReservationMessage(res.ID, setting.NoticeChannelID, msg.ID); err != nil {
		b.logger.Error("save reservation message metadata", "error", err)
	}

	return nil
}

func (b *Bot) handleReservationComponent(s *discordgo.Session, i *discordgo.InteractionCreate, action, resID string) error {
	userID := interactionUserID(i)
	join := action == "join"

	res, changed, err := b.store.SetParticipant(resID, userID, join)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrReservationNotFound):
			return respondEphemeral(s, i, "존재하지 않는 내전 예약입니다.")
		case errors.Is(err, store.ErrReservationClosed):
			return respondEphemeral(s, i, "이미 시작되었거나 종료된 내전입니다.")
		default:
			return err
		}
	}

	if !changed {
		if join {
			return respondEphemeral(s, i, "이미 참가 신청되어 있습니다.")
		}
		return respondEphemeral(s, i, "참가 신청 내역이 없습니다.")
	}

	content, components := buildReservationMessage(res, res.Status != store.StatusOpen)
	return respondUpdate(s, i, content, components)
}

func buildReservationMessage(res *store.Reservation, disabled bool) (string, []discordgo.MessageComponent) {
	statusLabel := ""
	switch res.Status {
	case store.StatusRunning:
		statusLabel = " [진행 중]"
	case store.StatusFinished:
		statusLabel = " [종료]"
	}

	content := fmt.Sprintf(
		"**[내전 예약]%s %s**\n- 주최자: <@%s>\n- 일시: %s\n- 참가자 (%d/10): %s",
		statusLabel,
		res.Title,
		res.HostID,
		res.ScheduledAt,
		len(res.Participants),
		formatMentions(res.Participants),
	)

	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					Label:    "참가",
					Style:    discordgo.SuccessButton,
					CustomID: "res:join:" + res.ID,
					Disabled: disabled,
				},
				discordgo.Button{
					Label:    "참가 취소",
					Style:    discordgo.DangerButton,
					CustomID: "res:leave:" + res.ID,
					Disabled: disabled,
				},
			},
		},
	}

	return content, components
}
