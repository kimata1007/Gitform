package api

type Request struct {
	Action string `json:"action"`
	Path   string `json:"path,omitempty"`
	After  int64  `json:"after,omitempty"`
}

type Response struct {
	OK      bool     `json:"ok"`
	Message string   `json:"message,omitempty"`
	Lines   []string `json:"lines,omitempty"`
}
