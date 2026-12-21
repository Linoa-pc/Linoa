package core

import "github.com/studio-nosa/linoa/server/internal/store"

var allPermissions = []string{
	"manage_community",
	"manage_channels",
	"manage_roles",
	"moderate_members",
	"manage_join_requests",
	"manage_messages",
	"create_invites",
	"send_messages",
	"attach_files",
	"add_reactions",
	"mention_everyone",
}

var knownPermissions = map[string]bool{
	"manage_community":     true,
	"manage_channels":      true,
	"manage_roles":         true,
	"moderate_members":     true,
	"manage_join_requests": true,
	"manage_messages":      true,
	"create_invites":       true,
	"send_messages":        true,
	"attach_files":         true,
	"add_reactions":        true,
	"mention_everyone":     true,
}

var channelScopedPermissions = map[string]bool{
	"send_messages":   true,
	"attach_files":    true,
	"add_reactions":   true,
	"manage_messages": true,
}

var defaultEveryonePermissions = []string{"send_messages", "attach_files", "add_reactions"}

func isOwner(c *store.Community, m *store.Member) bool {
	return c != nil && m != nil && m.UserHandle == c.OwnerHandle
}

func allPermSet() map[string]bool {
	out := make(map[string]bool, len(allPermissions))
	for _, p := range allPermissions {
		out[p] = true
	}
	return out
}

// communityPermissions returns the effective community-wide permissions of member.
func communityPermissions(c *store.Community, m *store.Member, roles []*store.Role) map[string]bool {
	out := make(map[string]bool)
	if m == nil {
		return out
	}
	if isOwner(c, m) {
		return allPermSet()
	}
	byID := make(map[string]*store.Role, len(roles))
	for _, r := range roles {
		byID[r.RoleID] = r
	}
	held := map[string]bool{}
	for _, r := range roles {
		if r.IsEveryone {
			held[r.RoleID] = true
		}
	}
	for _, id := range m.Roles {
		held[id] = true
	}
	for id := range held {
		if r, ok := byID[id]; ok {
			for _, p := range r.Permissions {
				if knownPermissions[p] {
					out[p] = true
				}
			}
		}
	}
	return out
}

// memberRank returns the highest position among the member's roles (0 if none).
func memberRank(m *store.Member, roles []*store.Role) int {
	if m == nil {
		return 0
	}
	held := map[string]bool{}
	for _, id := range m.Roles {
		held[id] = true
	}
	rank := 0
	for _, r := range roles {
		if held[r.RoleID] && r.Position > rank {
			rank = r.Position
		}
	}
	return rank
}

func canViewChannel(c *store.Community, m *store.Member, ch *store.Channel, roles []*store.Role) bool {
	if c == nil || m == nil || ch == nil {
		return false
	}
	if ch.Visibility == "public" {
		return true
	}
	if isOwner(c, m) {
		return true
	}
	perms := communityPermissions(c, m, roles)
	if perms["manage_channels"] {
		return true
	}
	held := map[string]bool{}
	for _, id := range m.Roles {
		held[id] = true
	}
	for _, rid := range ch.AllowedRoles {
		if held[rid] {
			return true
		}
	}
	return false
}

// channelPermissions computes effective channel-scoped permissions including overrides.
func channelPermissions(c *store.Community, m *store.Member, ch *store.Channel, roles []*store.Role) map[string]bool {
	out := make(map[string]bool)
	if c == nil || m == nil || ch == nil {
		return out
	}
	if isOwner(c, m) {
		return allPermSet()
	}
	byID := make(map[string]*store.Role, len(roles))
	for _, r := range roles {
		byID[r.RoleID] = r
	}
	held := map[string]bool{}
	for _, r := range roles {
		if r.IsEveryone {
			held[r.RoleID] = true
		}
	}
	for _, id := range m.Roles {
		held[id] = true
	}
	overrides := make(map[string]store.ChannelOverride, len(ch.Overrides))
	for _, o := range ch.Overrides {
		overrides[o.RoleID] = o
	}
	for id := range held {
		r, ok := byID[id]
		if !ok {
			continue
		}
		contrib := map[string]bool{}
		for _, p := range r.Permissions {
			if knownPermissions[p] {
				contrib[p] = true
			}
		}
		if o, ok := overrides[id]; ok {
			for _, p := range o.Allow {
				if channelScopedPermissions[p] {
					contrib[p] = true
				}
			}
			for _, p := range o.Deny {
				if channelScopedPermissions[p] {
					delete(contrib, p)
				}
			}
		}
		for p := range contrib {
			out[p] = true
		}
	}
	return out
}

func hasPerm(perms map[string]bool, p string) bool { return perms[p] }

func subsetOf(target, source map[string]bool) bool {
	for p := range target {
		if !source[p] {
			return false
		}
	}
	return true
}

func permissionSet(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, p := range list {
		out[p] = true
	}
	return out
}
