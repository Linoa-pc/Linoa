package gateway

import (
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/store"
)

func TestShouldWakeMemberNotificationPrefs(t *testing.T) {
	member := &store.Member{UserHandle: "alice@server.example", Roles: []string{"rol_mod"}}
	payload := wakePayload{
		Mentions:     []string{"bob@server.example"},
		MentionRoles: []string{"rol_mod"},
	}
	// Default all.
	if !shouldWakeMember(nil, "com_1", "chn_1", member, wakePayload{}) {
		t.Fatalf("default should wake")
	}
	// Community muted.
	prefs := &store.NotificationPrefs{Communities: map[string]string{"com_1": "none"}, Channels: map[string]string{}}
	if shouldWakeMember(prefs, "com_1", "chn_1", member, payload) {
		t.Fatalf("community mute should suppress wake")
	}
	// Channel override beats community.
	prefs = &store.NotificationPrefs{
		Communities: map[string]string{"com_1": "none"},
		Channels:    map[string]string{"chn_1": "all"},
	}
	if !shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{}) {
		t.Fatalf("channel all override should wake")
	}
	// Mentions-only: no direct mention, but role mentioned.
	prefs = &store.NotificationPrefs{Communities: map[string]string{"com_1": "mentions"}, Channels: map[string]string{}}
	if !shouldWakeMember(prefs, "com_1", "chn_1", member, payload) {
		t.Fatalf("role mention should wake")
	}
	if shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{Mentions: []string{"bob@server.example"}}) {
		t.Fatalf("no mention should not wake")
	}
	if !shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{Mentions: []string{"alice@server.example"}}) {
		t.Fatalf("direct mention should wake")
	}
	if !shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{MentionEveryone: true}) {
		t.Fatalf("everyone mention should wake")
	}
	// Thread mute suppresses replies in that thread only.
	prefs = &store.NotificationPrefs{
		Communities: map[string]string{}, Channels: map[string]string{},
		Threads: map[string]string{"evt_root1": "none"},
	}
	if shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{ReplyTo: "evt_root1"}) {
		t.Fatalf("muted thread should suppress wake")
	}
	if !shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{ReplyTo: "evt_other"}) {
		t.Fatalf("other thread should still wake")
	}
	// Quiet hours window evaluation (including overnight windows).
	q := &store.QuietHours{Enabled: true, Start: "22:00", End: "07:00", TimezoneOffsetMinutes: 540}
	if !quietHoursActive(q, time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)) { // 23:00 JST
		t.Fatalf("expected quiet at 23:00 local")
	}
	if quietHoursActive(q, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) { // 09:00 JST
		t.Fatalf("expected not quiet at 09:00 local")
	}
	if !quietHoursActive(q, time.Date(2026, 12, 20, 21, 30, 0, 0, time.UTC)) { // 06:30 JST
		t.Fatalf("expected quiet at 06:30 local")
	}
	if quietHoursActive(&store.QuietHours{Enabled: false, Start: "22:00", End: "07:00"}, time.Now()) {
		t.Fatalf("disabled quiet hours should be inactive")
	}
	// Quiet hours suppress wakes, unless mentions break through.
	prefs = &store.NotificationPrefs{
		Communities: map[string]string{}, Channels: map[string]string{},
		QuietHours: store.QuietHours{
			Enabled: true, Start: "00:00", End: "23:59", TimezoneOffsetMinutes: 0, AllowMentions: false,
		},
	}
	if shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{Mentions: []string{"alice@server.example"}}) {
		t.Fatalf("quiet hours should suppress all wakes when mentions not allowed")
	}
	prefs.QuietHours.AllowMentions = true
	if !shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{Mentions: []string{"alice@server.example"}}) {
		t.Fatalf("quiet hours should allow mentions when configured")
	}
	if shouldWakeMember(prefs, "com_1", "chn_1", member, wakePayload{}) {
		t.Fatalf("quiet hours should suppress non-mentions")
	}
}
