package bot

import "github.com/bwmarrin/discordgo"

type Command struct {
	Definition *discordgo.ApplicationCommand
	Handle     func(s *discordgo.Session, i *discordgo.InteractionCreate) error
}

func (b *Bot) defaultCommands() []Command {
	return []Command{
		pingCommand(),
		b.settingsCommand(),
		b.inhouseCommand(),
	}
}
