package metrics

type Event string

const (
	Firing      Event = "firing"
	Repeat      Event = "repeat"
	Resolved    Event = "resolved"
	MuteExpired Event = "mute_expired"
	Digest      Event = "digest"
	Test        Event = "test"
)

type Message struct {
	Event       Event   `json:"event"`
	Urgency     string  `json:"urgency"`
	Title       string  `json:"title"`
	Maintenance bool    `json:"maintenance,omitzero"`
	Link        string  `json:"link,omitzero"`
	Note        string  `json:"note,omitzero"`
	Alerts      []Alert `json:"alerts,omitzero"`
}

type Alert struct {
	Title        string `json:"title"`
	When         string `json:"when,omitzero"`
	Host         string `json:"host,omitzero"`
	Detail       string `json:"detail,omitzero"`
	Value        string `json:"value,omitzero"`
	Threshold    string `json:"threshold,omitzero"`
	Seconds      int64  `json:"duration_seconds,omitzero"`
	SinceOpened  bool   `json:"since_opened,omitzero"`
	Recovered    bool   `json:"recovered,omitzero"`
	Closed       bool   `json:"closed,omitzero"`
	Acknowledged bool   `json:"acknowledged,omitzero"`
	Link         string `json:"link,omitzero"`
	Runbook      string `json:"runbook,omitzero"`
}
