package domain

// PageRequest is what the user marked on workers' pages and sent them in one go.
type PageRequest struct {
	ID      string              `json:"id"`
	Workers []PageRequestWorker `json:"workers"`
}

// PageRequestWorker is one worker's part of a PageRequest.
type PageRequestWorker struct {
	SessionID SessionID           `json:"sessionId"`
	Name      string              `json:"name"`
	Changes   []PageRequestChange `json:"changes"`
}

// PageRequestChange is one thing the user marked on a page and what they wrote about it.
type PageRequestChange struct {
	Number  int    `json:"number" minimum:"1"`
	Kind    string `json:"kind" maxLength:"60" description:"What was marked, such as Button or Heading."`
	Text    string `json:"text,omitempty" maxLength:"1000" description:"The words on what was marked."`
	Comment string `json:"comment" maxLength:"4096"`
}
