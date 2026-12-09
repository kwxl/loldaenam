package bot

import (
	"fmt"
	"time"

	"github.com/bwmarrin/discordgo"
)

func pingCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "ping",
			Description: "Check bot latency",
		},
		Handle: func(s *discordgo.Session, i *discordgo.InteractionCreate) error {
			latency := s.HeartbeatLatency().Round(time.Millisecond)
			return s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
				Type: discordgo.InteractionResponseChannelMessageWithSource,
				Data: &discordgo.InteractionResponseData{
					Content:         fmt.Sprintf("Pong! (%s)", latency),
					AllowedMentions: noAllowedMentions,
				},
			})
		},
	}
}
