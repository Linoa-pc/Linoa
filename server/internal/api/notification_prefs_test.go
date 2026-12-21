package api

import (
	"net/http"
	"testing"
)

func TestNotificationPreferences(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")

	resp, out := doReq(t, "GET", base+"/api/v1/users/@me/notification-prefs", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].(map[string]any)) != 0 || len(out["channels"].(map[string]any)) != 0 {
		t.Fatalf("initial prefs: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "PUT", base+"/api/v1/users/@me/notification-prefs", alice, map[string]any{
		"communities": map[string]any{"com_abc": "none"},
		"channels":    map[string]any{"chn_abc": "mentions"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set prefs: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/users/@me/notification-prefs", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get prefs: %d %v", resp.StatusCode, out)
	}
	if out["communities"].(map[string]any)["com_abc"] != "none" || out["channels"].(map[string]any)["chn_abc"] != "mentions" {
		t.Fatalf("unexpected prefs: %v", out)
	}
	// Other users have separate prefs.
	resp, out = doReq(t, "GET", base+"/api/v1/users/@me/notification-prefs", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].(map[string]any)) != 0 {
		t.Fatalf("bob prefs should be empty: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "PUT", base+"/api/v1/users/@me/notification-prefs", alice, map[string]any{
		"communities": map[string]any{"com_abc": "loud"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid level status %d", resp.StatusCode)
	}

	// Thread preferences and quiet hours round-trip.
	resp, out = doReq(t, "PUT", base+"/api/v1/users/@me/notification-prefs", alice, map[string]any{
		"communities": map[string]any{"com_abc": "mentions"},
		"channels":    map[string]any{},
		"threads":     map[string]any{"evt_root": "none"},
		"quiet_hours": map[string]any{
			"enabled": true, "start": "22:00", "end": "07:00",
			"timezone_offset_minutes": 540, "allow_mentions": true,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set threads/quiet: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/users/@me/notification-prefs", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get threads/quiet: %d %v", resp.StatusCode, out)
	}
	if out["threads"].(map[string]any)["evt_root"] != "none" {
		t.Fatalf("thread pref missing: %v", out)
	}
	qh, _ := out["quiet_hours"].(map[string]any)
	if qh == nil || qh["enabled"] != true || qh["start"] != "22:00" || qh["end"] != "07:00" || qh["timezone_offset_minutes"].(float64) != 540 {
		t.Fatalf("quiet hours missing: %v", out["quiet_hours"])
	}
	// Omitting threads/quiet_hours preserves them (older clients).
	resp, out = doReq(t, "PUT", base+"/api/v1/users/@me/notification-prefs", alice, map[string]any{
		"communities": map[string]any{"com_abc": "none"},
		"channels":    map[string]any{},
	})
	if resp.StatusCode != http.StatusOK || out["threads"].(map[string]any)["evt_root"] != "none" {
		t.Fatalf("preserve threads: %d %v", resp.StatusCode, out)
	}
	if qh, _ := out["quiet_hours"].(map[string]any); qh == nil || qh["enabled"] != true {
		t.Fatalf("preserve quiet hours: %v", out["quiet_hours"])
	}
	// Invalid quiet-hours window is rejected.
	resp, _ = doReq(t, "PUT", base+"/api/v1/users/@me/notification-prefs", alice, map[string]any{
		"communities": map[string]any{}, "channels": map[string]any{},
		"quiet_hours": map[string]any{"enabled": true, "start": "22:00", "end": "22:00", "timezone_offset_minutes": 0},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid quiet hours status %d", resp.StatusCode)
	}
}
