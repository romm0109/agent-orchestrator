package domain

// MaxShownApps caps the workers' apps open side by side.
const MaxShownApps = 4

// ShownApps are the workers whose apps are open beside a session's chat.
type ShownApps struct {
	Sessions []SessionID `json:"sessions"`
	Revision int64       `json:"revision" description:"Grows with each request, so showing the same apps again opens them again."`
}
