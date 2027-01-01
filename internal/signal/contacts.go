package signal

import "strings"

// Contact mirrors the daemon's `listContacts` result
// (JsonContact in signal-cli), limited to the fields the
// UI needs.
type Contact struct {
	Number    string   `json:"number,omitempty"`
	UUID      string   `json:"uuid,omitempty"`
	Name      string   `json:"name,omitempty"`
	NickName  string   `json:"nickName,omitempty"`
	Profile   *Profile `json:"profile,omitempty"`
	IsBlocked bool     `json:"isBlocked,omitempty"`
	IsHidden  bool     `json:"isHidden,omitempty"` // removed from the contact list
	// ExpirationTime is the chat's disappearing-messages timer in
	// seconds (0 = off). signal-cli applies it by itself when sending.
	ExpirationTime int `json:"messageExpirationTime,omitempty"`
}

// Profile is a contact's profile (JsonContact.Profile).
type Profile struct {
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
	About      string `json:"about,omitempty"`
	HasAvatar  bool   `json:"hasAvatar,omitempty"`
}

// DisplayName picks the name to show: nickname, contact name,
// profile name, phone number, then "Unknown".
func DisplayName(c Contact) string {
	if c.NickName != "" {
		return c.NickName
	}
	if c.Name != "" {
		return c.Name
	}
	if c.Profile != nil {
		if profileName := strings.TrimSpace(c.Profile.GivenName + " " + c.Profile.FamilyName); profileName != "" {
			return profileName
		}
	}
	if c.Number != "" {
		return c.Number
	}
	return "Unknown"
}

// Group mirrors the daemon's `listGroups` result, limited to
// the fields the UI needs.
type Group struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	IsMember    bool   `json:"isMember"`
	IsBlocked   bool   `json:"isBlocked,omitempty"`
	// ExpirationTime: see Contact.
	ExpirationTime int                  `json:"messageExpirationTime,omitempty"`
	Members        []GroupMember        `json:"members,omitempty"`
	Admins         []GroupMemberAddress `json:"admins,omitempty"`
}

// GroupMember is one member of a group (number and UUID).
type GroupMember struct {
	Number  string `json:"number,omitempty"`
	UUID    string `json:"uuid,omitempty"`
	IsAdmin bool   `json:"isAdmin,omitempty"`
}

// GroupMemberAddress is a pending/requesting/admin member
// identified by number and UUID.
type GroupMemberAddress struct {
	Number string `json:"number,omitempty"`
	UUID   string `json:"uuid,omitempty"`
}
