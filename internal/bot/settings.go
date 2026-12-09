package bot

import (
	"fmt"

	"github.com/bwmarrin/discordgo"

	"github.com/kwxl/loldaenam/internal/store"
)

func (b *Bot) settingsCommand() Command {
	perm := int64(discordgo.PermissionManageServer)
	dmPerm := false

	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "설정",
			Description:              "내전 안내 채널과 대기 음성방을 설정합니다",
			DefaultMemberPermissions: &perm,
			DMPermission:             &dmPerm,
		},
		Handle: b.handleSettingsCommand,
	}
}

func (b *Bot) handleSettingsCommand(s *discordgo.Session, i *discordgo.InteractionCreate) error {
	if i.GuildID == "" {
		return respondEphemeral(s, i, "서버 채널에서만 사용할 수 있습니다.")
	}
	if !isAdmin(i) {
		return respondEphemeral(s, i, "서버 관리자만 설정을 변경할 수 있습니다.")
	}

	setting := b.store.GetGuildSetting(i.GuildID)
	content, components := buildSettingsView(setting)
	return respondEphemeral(s, i, content, components...)
}

func (b *Bot) handleSettingsComponent(s *discordgo.Session, i *discordgo.InteractionCreate, kind string) error {
	if i.GuildID == "" || !isAdmin(i) {
		return respondEphemeral(s, i, "서버 관리자만 설정을 변경할 수 있습니다.")
	}

	values := i.MessageComponentData().Values
	if len(values) == 0 {
		return respondEphemeral(s, i, "선택된 채널이 없습니다.")
	}
	channelID := values[0]

	var (
		setting store.GuildSetting
		err     error
	)
	switch kind {
	case "notice":
		setting, err = b.store.SetNoticeChannel(i.GuildID, channelID)
	case "voice":
		setting, err = b.store.SetWaitingVoiceChannel(i.GuildID, channelID)
	default:
		return nil
	}
	if err != nil {
		return fmt.Errorf("save guild setting: %w", err)
	}

	content, components := buildSettingsView(setting)
	return respondUpdate(s, i, content, components)
}

func buildSettingsView(setting store.GuildSetting) (string, []discordgo.MessageComponent) {
	content := fmt.Sprintf(
		"**내전 봇 서버 설정**\n- 안내 채널: %s\n- 대기 음성방: %s\n\n아래 드롭다운에서 각 채널을 변경할 수 있습니다.",
		mentionChannel(setting.NoticeChannelID),
		mentionChannel(setting.WaitingVoiceChannelID),
	)

	minVal := 1
	noticeMenu := discordgo.SelectMenu{
		MenuType:     discordgo.ChannelSelectMenu,
		CustomID:     "settings:notice",
		Placeholder:  "안내 채널 (텍스트 채널) 선택",
		MinValues:    &minVal,
		MaxValues:    1,
		ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText},
	}
	if setting.NoticeChannelID != "" {
		noticeMenu.DefaultValues = []discordgo.SelectMenuDefaultValue{{
			ID:   setting.NoticeChannelID,
			Type: discordgo.SelectMenuDefaultValueChannel,
		}}
	}

	voiceMenu := discordgo.SelectMenu{
		MenuType:     discordgo.ChannelSelectMenu,
		CustomID:     "settings:voice",
		Placeholder:  "대기 음성방 (음성 채널) 선택",
		MinValues:    &minVal,
		MaxValues:    1,
		ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildVoice},
	}
	if setting.WaitingVoiceChannelID != "" {
		voiceMenu.DefaultValues = []discordgo.SelectMenuDefaultValue{{
			ID:   setting.WaitingVoiceChannelID,
			Type: discordgo.SelectMenuDefaultValueChannel,
		}}
	}

	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{noticeMenu}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{voiceMenu}},
	}
	return content, components
}
