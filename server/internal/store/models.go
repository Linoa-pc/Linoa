package store

type User struct {
	UserID          string
	Localpart       string
	DisplayName     string
	Bio             string
	AvatarJSON      *string
	IdentityKeyJSON *string
	DMPolicy        string
	Email           *string
	EmailVerified   bool
	PasswordHash    string
	CreatedAt       string
	IsAdmin         bool
	IsBot           bool
	PresenceStatus  string
	StatusText      string
	StatusEmoji     string
	DeletedAt       *string
}

type ServerSettings struct {
	DisplayName               string
	Description               string
	RegistrationMode          string
	DirectoryEnabled          bool
	PowEnabled                bool
	EmailVerificationRequired bool
	SetupCompleted            bool
	UpdatedAt                 string
}

type Device struct {
	DeviceID         string
	UserID           string
	Name             string
	CreatedAt        string
	RevokedAt        *string
	DeviceKeyID      *string
	DeviceKey        *string
	IdentityCertJSON *string
}

type Session struct {
	SessionID        string
	UserID           string
	DeviceID         string
	CreatedAt        string
	RevokedAt        *string
	AccessTokenHash  string
	AccessExpiresAt  string
	RefreshTokenHash string
	RefreshExpiresAt string
}

type Community struct {
	CommunityID     string
	Localpart       string
	AuthorityHost   string
	Name            string
	Description     string
	IconJSON        *string
	Visibility      string
	JoinPolicy      string
	OwnerHandle     string
	HistoryFloorSeq uint64
	LatestSeq       uint64
	CreatedAt       string
	MigratedFrom    string
	Frozen          bool
}

type ChannelOverride struct {
	RoleID string   `json:"role_id"`
	Allow  []string `json:"allow"`
	Deny   []string `json:"deny"`
}

type Channel struct {
	ChannelID       string
	CommunityID     string
	Name            string
	Topic           *string
	Category        *string
	Position        int
	Visibility      string
	AllowedRoles    []string
	Overrides       []ChannelOverride
	SlowmodeSeconds int
	CreatedAt       string
}

type Role struct {
	RoleID      string
	CommunityID string
	Name        string
	Color       *string
	Position    int
	Permissions []string
	Mentionable bool
	IsEveryone  bool
	CreatedAt   string
}

type Member struct {
	CommunityID    string
	UserHandle     string
	UserID         string
	DisplayName    string
	AvatarJSON     *string
	Roles          []string
	JoinedAt       string
	TimedOutUntil  *string
	IsBot          bool
	PresenceStatus string
	StatusText     string
	StatusEmoji    string
}

type BotCommand struct {
	CommandID      string
	BotUserID      string
	Name           string
	Description    string
	ArgsHint       string
	CreatedAt      string
	UpdatedAt      string
	BotLocalpart   string
	BotDisplayName string
	BotAvatarJSON  *string
}

type OAuthApp struct {
	AppID            string
	OwnerUserID      string
	Name             string
	Description      string
	ClientID         string
	ClientSecretHash *string
	RedirectURIs     []string
	Scopes           []string
	CreatedAt        string
	RevokedAt        *string
}

type OAuthCode struct {
	CodeHash            string
	AppID               string
	UserID              string
	RedirectURI         string
	Scope               string
	CodeChallenge       string
	CodeChallengeMethod string
	ExpiresAt           string
	CreatedAt           string
}

type OAuthToken struct {
	TokenID          string
	AppID            string
	UserID           string
	DeviceID         string
	AccessTokenHash  string
	RefreshTokenHash string
	Scope            string
	AccessExpiresAt  string
	RefreshExpiresAt string
	CreatedAt        string
	RevokedAt        *string
	LastUsedAt       *string
}

type Ban struct {
	CommunityID string
	UserHandle  string
	Reason      *string
	CreatedAt   string
}

type ReadState struct {
	UserID      string
	ChannelID   string
	LastReadSeq uint64
	UpdatedAt   string
}
