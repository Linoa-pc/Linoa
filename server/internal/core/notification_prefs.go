package core

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/store"
)

// NotificationPrefsInput is the wire representation of a user's notification settings.
type NotificationPrefsInput struct {
	Communities map[string]string `json:"communities"`
	Channels    map[string]string `json:"channels"`
	Threads     map[string]string `json:"threads"`
	QuietHours  *store.QuietHours `json:"quiet_hours,omitempty"`
}

var quietTimeRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func validateNotifyLevel(level string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(level))
	switch v {
	case "all", "mentions", "none":
		return v, nil
	default:
		return "", fmt.Errorf("%w: invalid notification level %q", ErrInvalid, level)
	}
}

func normalizeNotifyMap(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	if len(in) > 1000 {
		return nil, fmt.Errorf("%w: too many notification preferences", ErrInvalid)
	}
	for rawID, rawLevel := range in {
		id := strings.TrimSpace(rawID)
		if id == "" || len(id) > 128 {
			return nil, fmt.Errorf("%w: invalid notification target", ErrInvalid)
		}
		level, err := validateNotifyLevel(rawLevel)
		if err != nil {
			return nil, err
		}
		out[id] = level
	}
	return out, nil
}

func validateQuietHours(in store.QuietHours) (store.QuietHours, error) {
	out := in
	out.Start = strings.TrimSpace(out.Start)
	out.End = strings.TrimSpace(out.End)
	out.TimezoneOffsetMinutes = in.TimezoneOffsetMinutes
	if out.TimezoneOffsetMinutes < -840 || out.TimezoneOffsetMinutes > 840 {
		return out, fmt.Errorf("%w: timezone_offset_minutes must be between -840 and 840", ErrInvalid)
	}
	if out.Enabled {
		if !quietTimeRe.MatchString(out.Start) || !quietTimeRe.MatchString(out.End) {
			return out, fmt.Errorf("%w: quiet hours start/end must be HH:MM", ErrInvalid)
		}
		if out.Start == out.End {
			return out, fmt.Errorf("%w: quiet hours start and end must differ", ErrInvalid)
		}
	} else if out.Start != "" && !quietTimeRe.MatchString(out.Start) {
		return out, fmt.Errorf("%w: quiet hours start must be HH:MM", ErrInvalid)
	} else if out.End != "" && !quietTimeRe.MatchString(out.End) {
		return out, fmt.Errorf("%w: quiet hours end must be HH:MM", ErrInvalid)
	}
	return out, nil
}

func (s *Service) notificationPrefsInput(prefs *store.NotificationPrefs) *NotificationPrefsInput {
	quiet := prefs.QuietHours
	return &NotificationPrefsInput{
		Communities: prefs.Communities,
		Channels:    prefs.Channels,
		Threads:     prefs.Threads,
		QuietHours:  &quiet,
	}
}

func (s *Service) GetNotificationPrefs(ctx context.Context, user *store.User) (*NotificationPrefsInput, error) {
	if user == nil {
		return nil, ErrForbidden
	}
	prefs, err := s.st.GetNotificationPrefs(ctx, user.UserID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return s.notificationPrefsInput(prefs), nil
}

func (s *Service) SetNotificationPrefs(ctx context.Context, user *store.User, in NotificationPrefsInput) (*NotificationPrefsInput, error) {
	if user == nil {
		return nil, ErrForbidden
	}
	existing, err := s.st.GetNotificationPrefs(ctx, user.UserID)
	if err != nil {
		existing = &store.NotificationPrefs{
			Communities: map[string]string{}, Channels: map[string]string{}, Threads: map[string]string{},
		}
	}
	communities, err := normalizeNotifyMap(in.Communities)
	if err != nil {
		return nil, err
	}
	channels, err := normalizeNotifyMap(in.Channels)
	if err != nil {
		return nil, err
	}
	threads := existing.Threads
	if in.Threads != nil {
		threads, err = normalizeNotifyMap(in.Threads)
		if err != nil {
			return nil, err
		}
	}
	if threads == nil {
		threads = map[string]string{}
	}
	quiet := existing.QuietHours
	if in.QuietHours != nil {
		quiet, err = validateQuietHours(*in.QuietHours)
		if err != nil {
			return nil, err
		}
	}
	if err := s.st.ReplaceNotificationPrefs(ctx, user.UserID, &store.NotificationPrefs{
		Communities: communities, Channels: channels, Threads: threads, QuietHours: quiet,
	}); err != nil {
		return nil, mapStoreErr(err)
	}
	return &NotificationPrefsInput{Communities: communities, Channels: channels, Threads: threads, QuietHours: &quiet}, nil
}
