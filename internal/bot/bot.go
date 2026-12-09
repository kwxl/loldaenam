package bot

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/bwmarrin/discordgo"

	"github.com/kwxl/loldaenam/internal/config"
	"github.com/kwxl/loldaenam/internal/store"
	"github.com/kwxl/loldaenam/internal/web"
)

type Bot struct {
	session  *discordgo.Session
	guildID  string
	store    *store.Store
	web      *web.Server
	commands map[string]Command
	defs     []*discordgo.ApplicationCommand
	logger   *slog.Logger

	sessionsMu sync.RWMutex
	sessions   map[string]*InhouseSession
}

func New(cfg config.Config, st *store.Store, webSrv *web.Server, logger *slog.Logger) (*Bot, error) {
	session, err := discordgo.New("Bot " + cfg.Token)
	if err != nil {
		return nil, fmt.Errorf("create discord session: %w", err)
	}

	session.Identify.Intents = discordgo.IntentsGuilds | discordgo.IntentsGuildVoiceStates

	b := &Bot{
		session:  session,
		guildID:  cfg.GuildID,
		store:    st,
		web:      webSrv,
		commands: make(map[string]Command),
		logger:   logger,
		sessions: make(map[string]*InhouseSession),
	}

	registered := b.defaultCommands()
	b.defs = make([]*discordgo.ApplicationCommand, 0, len(registered))

	for _, cmd := range registered {
		name := cmd.Definition.Name
		if _, exists := b.commands[name]; exists {
			return nil, fmt.Errorf("duplicate command name: %s", name)
		}
		b.commands[name] = cmd
		b.defs = append(b.defs, cmd.Definition)
	}

	session.AddHandler(b.onReady)
	session.AddHandler(b.onInteractionCreate)
	session.AddHandler(b.onVoiceStateUpdate)

	return b, nil
}

func (b *Bot) Run(ctx context.Context) error {
	// Capture the initial READY event before opening so the application ID is guaranteed available.
	readyCh := make(chan *discordgo.Ready, 1)
	b.session.AddHandlerOnce(func(_ *discordgo.Session, r *discordgo.Ready) {
		readyCh <- r
	})

	if err := b.session.Open(); err != nil {
		return fmt.Errorf("open discord gateway: %w", err)
	}
	defer func() {
		if err := b.session.Close(); err != nil {
			b.logger.Error("close discord session", "error", err)
		}
	}()

	var ready *discordgo.Ready
	select {
	case ready = <-readyCh:
	case <-ctx.Done():
		return nil
	}

	if err := b.syncCommands(ctx, ready); err != nil {
		return err
	}

	b.logger.Info("bot is running")
	<-ctx.Done()
	b.logger.Info("shutting down bot")

	return nil
}

func (b *Bot) syncCommands(ctx context.Context, ready *discordgo.Ready) error {
	appID := ""
	if ready.Application != nil {
		appID = ready.Application.ID
	}
	if appID == "" && ready.User != nil {
		appID = ready.User.ID
	}
	if appID == "" {
		return fmt.Errorf("resolve application ID from READY event")
	}

	_, err := b.session.ApplicationCommandBulkOverwrite(appID, b.guildID, b.defs, discordgo.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("register slash commands: %w", err)
	}

	scope := "global"
	if b.guildID != "" {
		scope = "guild:" + b.guildID
	}
	b.logger.Info("slash commands synced", "count", len(b.defs), "scope", scope)

	return nil
}

func (b *Bot) onReady(_ *discordgo.Session, r *discordgo.Ready) {
	b.logger.Info("connected to discord", "user", r.User.Username, "id", r.User.ID)
}

func (b *Bot) onInteractionCreate(s *discordgo.Session, i *discordgo.InteractionCreate) {
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		name := i.ApplicationCommandData().Name
		cmd, ok := b.commands[name]
		if !ok {
			return
		}
		if err := cmd.Handle(s, i); err != nil {
			b.logger.Error("command failed", "command", name, "error", err)
		}

	case discordgo.InteractionMessageComponent:
		customID := i.MessageComponentData().CustomID
		if err := b.dispatchComponent(s, i, customID); err != nil {
			b.logger.Error("component interaction failed", "custom_id", customID, "error", err)
		}
	}
}

func (b *Bot) dispatchComponent(s *discordgo.Session, i *discordgo.InteractionCreate, customID string) error {
	parts := strings.Split(customID, ":")
	if len(parts) < 2 {
		return nil
	}

	switch parts[0] {
	case "settings":
		return b.handleSettingsComponent(s, i, parts[1])
	case "res":
		if len(parts) == 3 {
			return b.handleReservationComponent(s, i, parts[1], parts[2])
		}
	case "dmrole":
		if len(parts) == 4 {
			return b.handleDMRoleComponent(s, i, parts[1], parts[2], parts[3])
		}
	case "inhouse":
		switch parts[1] {
		case "mode":
			if len(parts) == 4 {
				return b.handleTeamModeComponent(s, i, parts[2], parts[3])
			}
		case "skip":
			if len(parts) == 4 {
				return b.handleSkipLeaveComponent(s, i, parts[2], parts[3])
			}
		case "end":
			if len(parts) == 3 {
				return b.handleGameEndComponent(s, i, parts[2])
			}
		case "win":
			if len(parts) == 4 {
				return b.handleWinnerComponent(s, i, parts[2], parts[3])
			}
		case "post":
			if len(parts) == 4 {
				return b.handlePostGameComponent(s, i, parts[2], parts[3])
			}
		}
	}

	return nil
}
