package domain

// PluginUIContext says where one copy of a plugin's part is. Only the fields
// that make sense for its place are set.
type PluginUIContext struct {
	ProjectID   ProjectID `json:"projectId,omitempty"`
	WorkerID    SessionID `json:"workerId,omitempty"`
	WorkerName  string    `json:"workerName,omitempty"`
	PRURL       string    `json:"prUrl,omitempty"`
	PRNumber    int       `json:"prNumber,omitempty"`
	MessageID   string    `json:"messageId,omitempty"`
	MessageRole string    `json:"messageRole,omitempty" enum:"user,agent"`
	Column      string    `json:"column,omitempty"`
	Page        string    `json:"page,omitempty"`
}

// PluginUIPart is one thing a plugin adds to the screen.
type PluginUIPart struct {
	ID   string `json:"id"`
	Kind string `json:"kind" enum:"place,anywhere,floating,page,panel,settings"`
	Near string `json:"near,omitempty" enum:"sidebar.nav,sidebar.footer,sidebar.project,sidebar.worker,page.header,board.column,board.card,worker.header,worker.panel,worker.pr,chat.message,chat.composer,settings.page"`
	// Selector is the CSS selector of what a part of kind "anywhere" is next to.
	Selector string `json:"selector,omitempty"`
	Position string `json:"position,omitempty" enum:"before,inside-start,inside-end,after"`
	Title    string `json:"title,omitempty"`
	Icon     string `json:"icon,omitempty"`
}

// PluginChange tells the desktop app what to read again.
type PluginChange struct {
	Plugin PluginID `json:"plugin"`
	// Redraw is true when only the content of Parts changed, or of every part
	// when Parts is empty. Otherwise the plugin's state or parts changed.
	Redraw bool     `json:"redraw,omitempty"`
	Parts  []string `json:"parts,omitempty"`
}
