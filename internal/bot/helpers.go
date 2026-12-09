package bot

import (
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"
)

func interactionUserID(i *discordgo.InteractionCreate) string {
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User.ID
	}
	if i.User != nil {
		return i.User.ID
	}
	return ""
}

func interactionDisplayName(i *discordgo.InteractionCreate) string {
	if i.Member != nil {
		if i.Member.Nick != "" {
			return i.Member.Nick
		}
		if i.Member.User != nil {
			if i.Member.User.GlobalName != "" {
				return i.Member.User.GlobalName
			}
			return i.Member.User.Username
		}
	}
	if i.User != nil {
		if i.User.GlobalName != "" {
			return i.User.GlobalName
		}
		return i.User.Username
	}
	return "사용자"
}

func isAdmin(i *discordgo.InteractionCreate) bool {
	if i.Member == nil {
		return false
	}
	perms := i.Member.Permissions
	return perms&discordgo.PermissionAdministrator != 0 || perms&discordgo.PermissionManageServer != 0
}

var noAllowedMentions = &discordgo.MessageAllowedMentions{
	Parse: []discordgo.AllowedMentionType{},
}

func sendMessage(s *discordgo.Session, channelID, content string, components ...discordgo.MessageComponent) (*discordgo.Message, error) {
	return s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content:         content,
		Components:      components,
		AllowedMentions: noAllowedMentions,
	})
}

func editMessage(s *discordgo.Session, channelID, messageID, content string, components *[]discordgo.MessageComponent) (*discordgo.Message, error) {
	return s.ChannelMessageEditComplex(&discordgo.MessageEdit{
		Channel:         channelID,
		ID:              messageID,
		Content:         &content,
		Components:      components,
		AllowedMentions: noAllowedMentions,
	})
}

func respondEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate, content string, components ...discordgo.MessageComponent) error {
	return s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content:         content,
			Flags:           discordgo.MessageFlagsEphemeral,
			Components:      components,
			AllowedMentions: noAllowedMentions,
		},
	})
}

func respondUpdate(s *discordgo.Session, i *discordgo.InteractionCreate, content string, components []discordgo.MessageComponent) error {
	return s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseUpdateMessage,
		Data: &discordgo.InteractionResponseData{
			Content:         content,
			Components:      components,
			AllowedMentions: noAllowedMentions,
		},
	})
}

func mentionChannel(id string) string {
	if id == "" {
		return "미설정"
	}
	return fmt.Sprintf("<#%s>", id)
}

func formatMentions(ids []string) string {
	if len(ids) == 0 {
		return "없음"
	}
	parts := make([]string, len(ids))
	for idx, id := range ids {
		parts[idx] = fmt.Sprintf("<@%s>", id)
	}
	return strings.Join(parts, ", ")
}

func (b *Bot) resolveDisplayName(guildID, userID string) string {
	if m, err := b.session.State.Member(guildID, userID); err == nil && m != nil {
		return memberDisplayName(m)
	}
	if m, err := b.session.GuildMember(guildID, userID); err == nil && m != nil {
		return memberDisplayName(m)
	}
	if u, err := b.session.User(userID); err == nil && u != nil {
		if u.GlobalName != "" {
			return u.GlobalName
		}
		return u.Username
	}
	return userID
}

func memberDisplayName(m *discordgo.Member) string {
	if m.Nick != "" {
		return m.Nick
	}
	if m.User != nil {
		if m.User.GlobalName != "" {
			return m.User.GlobalName
		}
		return m.User.Username
	}
	return "알 수 없음"
}

func (b *Bot) getVoiceChannelMembers(guildID, channelID string) []string {
	guild, err := b.session.State.Guild(guildID)
	if err != nil || guild == nil {
		return nil
	}

	var users []string
	for _, vs := range guild.VoiceStates {
		if vs.ChannelID != channelID {
			continue
		}
		// Skip bot accounts in voice channels.
		if m, err := b.session.State.Member(guildID, vs.UserID); err == nil && m != nil && m.User != nil && m.User.Bot {
			continue
		}
		users = append(users, vs.UserID)
	}
	return users
}
