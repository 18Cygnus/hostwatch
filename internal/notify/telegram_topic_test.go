package notify_test

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_NOTIF_01_ARY107_ATopicIsSentAsANumberAndGeneralIsNotSent(t *testing.T) {
	t.Parallel()
	for topic, want := range map[string]string{"45": `{"chat_id":"-1001234567890","message_thread_id":45,"text":`, "": `{"chat_id":"-1001234567890","text":`,
		"1": `{"chat_id":"-1001234567890","text":`} {
		r := receive(t, nil)
		c := &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234567890", TopicID: topic}
		c.Normalize()
		if issues := c.Check(); len(issues) != 0 {
			t.Fatal(topic, issues)
		}
		if _, err := telegram(t, r, c, firing); err != nil {
			t.Fatal(err)
		}
		if body := r.only(t).body; !strings.HasPrefix(body, want) {
			t.Error(topic, body)
		}
	}
	for _, bad := range []string{"0", "-45", "+45", "045", "45/678", "General", "2147483648", "45\n"} {
		c := &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234567890", TopicID: bad}
		c.Normalize()
		if issues := c.Check(); len(issues) != 1 || issues[0].Field != "message_thread_id" {
			t.Error(bad, issues)
		}
	}
}

func TestFR_NOTIF_05_ARY107_WhatTelegramRefusesIsNamed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		chat   string
		status int
		said   string
		want   string
	}{
		{"-1001234", 400, "Bad Request: message thread not found", "telegram_no_topic (400)"},
		{"-1001234", 400, "Bad Request: TOPIC_DELETED", "telegram_no_topic (400)"},
		{"-1001234", 400, "Bad Request: chat not found", "telegram_not_in_chat (400)"},
		{"@alerts", 400, "Bad Request: chat not found", "telegram_not_in_chat (400)"},
		{"1234", 400, "Bad Request: chat not found", "http_4xx (400)"},
		{"-1001234", 403, "Forbidden: bot is not a member of the supergroup chat", "telegram_not_in_chat (403)"},
		{"-1001234", 403, "Forbidden: bot was kicked from the group chat", "telegram_not_in_chat (403)"},
		{"-1001234", 400, "Bad Request: not enough rights to send text messages to the chat", "telegram_no_rights (400)"},
		{"-1001234", 400, "Bad Request: have no rights to send a message", "telegram_no_rights (400)"},
		{"-1001234", 403, "Forbidden: CHAT_WRITE_FORBIDDEN", "telegram_no_rights (403)"},
		{"-1001234", 400, "Bad Request: need administrator rights in the channel chat", "telegram_no_rights (400)"},
		{"-1001234", 401, "Unauthorized", "http_4xx (401)"},
		{"-1001234", 500, "Internal Server Error: chat not found", "http_5xx (500)"},
	} {
		r := receive(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			io.WriteString(w, `{"ok":false,"error_code":`+strconv.Itoa(c.status)+`,"description":`+strconv.Quote(c.said)+`}`)
		})
		_, err := telegram(t, r, &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: c.chat}, firing)
		if err == nil || err.Error() != c.want {
			t.Error(c.chat, c.said, err)
		}
	}
	for _, body := range []string{"", "not json", `{"description":7}`, strings.Repeat(" ", 8192) + `{"description":"chat not found"}`} {
		r := receive(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(400)
			io.WriteString(w, body)
		})
		if _, err := telegram(t, r, &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234"}, firing); err == nil || err.Error() != "http_4xx (400)" {
			t.Error(len(body), err)
		}
	}
}

const topicNote = "The topic of this channel no longer exists, so this was sent to the group without it."

func refusingTopic(t *testing.T, said string, then int) (r *receiver) {
	r = receive(t, func(w http.ResponseWriter, _ *http.Request) {
		r.mu.Lock()
		body := r.hits[len(r.hits)-1].body
		r.mu.Unlock()
		if strings.Contains(body, "message_thread_id") {
			w.WriteHeader(400)
			io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: `+said+`"}`)
			return
		}
		w.WriteHeader(then)
	})
	return r
}

func TestFR_NOTIF_04_K2_ADeletedTopicIsSentOnceMoreWithoutIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		said      string
		then      int
		requests  int
		delivered bool
		want      string
	}{
		"deleted":                  {"message thread not found", 200, 2, true, "telegram_no_topic (400)"},
		"deleted, the other words": {"TOPIC_DELETED", 200, 2, true, "telegram_no_topic (400)"},
		"the group refuses too":    {"TOPIC_DELETED", 500, 2, false, "http_5xx (500)"},
		"closed, not deleted":      {"TOPIC_CLOSED", 200, 1, false, "telegram_topic_closed (400)"},
		"another refusal":          {"CHAT_RESTRICTED", 200, 1, false, "telegram_chat_restricted (400)"},
		"no text allowed":          {"CHAT_SEND_PLAIN_FORBIDDEN", 200, 1, false, "telegram_no_text (400)"},
		"banned":                   {"USER_BANNED_IN_CHANNEL", 200, 1, false, "telegram_banned (400)"},
	} {
		r := refusingTopic(t, c.said, c.then)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		result, err := notify.Send(ctx, &redirected{to: r.URL}, &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234", TopicID: "45"}, firing)
		if err == nil || err.Error() != c.want || result.Delivered != c.delivered || len(r.hits) != c.requests {
			t.Error(name, err, result.Delivered, len(r.hits))
			continue
		}
		if c.requests == 2 && (strings.Contains(r.hits[1].body, "message_thread_id") || strings.Count(r.hits[1].body, topicNote) != 1 || strings.Contains(r.hits[0].body, topicNote)) {
			t.Error(name, r.hits[0].body, r.hits[1].body)
		}
	}
}

func TestFR_NOTIF_04_K2_AnAnswerThatIsOnlyLateSendsNoSecondMessage(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	r := receive(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.WriteHeader(400)
		io.WriteString(w, `{"ok":false,"description":"Bad Request: message thread not found"}`)
	})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	result, err := notify.Send(ctx, &redirected{to: r.URL}, &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234", TopicID: "45"}, firing)
	if err == nil || result.Delivered {
		t.Fatal(err, result)
	}
	r.only(t)
}

type deletedTopic struct {
	mu     sync.Mutex
	sends  []string
	then   int
	takes  time.Duration
	during func()
}

func (d *deletedTopic) Do(r *http.Request, _ netguard.Options) (*http.Response, error) {
	body, _ := io.ReadAll(r.Body)
	if d.during != nil {
		d.during()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sends = append(d.sends, string(body))
	select {
	case <-r.Context().Done():
		return nil, &netguard.Error{Code: netguard.Timeout}
	case <-time.After(d.takes):
	}
	status, said := d.then, ""
	if strings.Contains(string(body), "message_thread_id") {
		status, said = 400, `{"description":"Bad Request: message thread not found"}`
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(said))}, nil
}

func (w *queueWorld) telegramTopic(client notify.Client) string {
	w.t.Helper()
	id := w.newID(ids.Channel)
	c := storeconfig.Channel{ID: id, Name: "team", Type: "telegram", Enabled: true, KeyID: w.key.ID(),
		ConfigEnc: w.key.Seal(secrets.ChannelConfig(id), []byte(`{"bot_token":"123456:TESTTESTTEST","chat_id":"-1001234","message_thread_id":"45"}`))}
	if err := w.db.Hostwatch.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error { return storeconfig.SaveChannel(w.ctx, tx, c) }); err != nil {
		w.t.Fatal(err)
	}
	w.config("INSERT INTO alert_rule_channels (rule_id, channel_id) VALUES ('rul_01JFSEED000000000000000001', ?)", id)
	w.out = notify.NewOutbox(w.db, w.key, client, w.publish, w.clock, discard)
	return id
}

func TestFR_NOTIF_04_K2_ADeletedTopicIsOneMessageAndLeavesTheChannelInTrouble(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	client := &deletedTopic{then: 200}
	incident := w.incident("wake")
	w.enqueue(w.telegramTopic(client), incident, "firing", 0)
	w.run(time.Hour, 5*time.Second)
	if len(client.sends) != 2 {
		t.Fatal(client.sends)
	}
	want(t, "row", w.queue(), []string{"sent 1 -"})
	want(t, "timeline", w.timeline(incident), []string{"notified: Alert sent to team"})
	want(t, "channel", []string{w.scalar(w.db.Hostwatch, "SELECT last_error || ' ' || (last_error_at - ?) FROM notification_channels", testkit.Epoch.Unix())},
		[]string{"telegram_no_topic (400) 0"})
}

func TestFR_NOTIF_04_K2_ADeletedTopicOnASlowServiceIsStillOneMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newQueueWorld(t)
		client := &deletedTopic{then: 200, takes: 9 * time.Second}
		w.enqueue(w.telegramTopic(client), w.incident("wake"), "firing", 0)
		w.run(time.Hour, 5*time.Second)
		if len(client.sends) != 2 {
			t.Error(len(client.sends), "requests, and every second one reached the group")
		}
		want(t, "row", w.queue(), []string{"sent 1 -"})
	})
}

func TestFR_NOTIF_04_K2_AServiceThatNeverAnswersIsGivenUpOnAfterTenSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newQueueWorld(t)
		w.enqueue(w.telegramTopic(&deletedTopic{takes: time.Hour}), w.incident("wake"), "firing", 0)
		began := time.Now()
		w.step()
		if took := time.Since(began); took != 10*time.Second {
			t.Error(took)
		}
		want(t, "row", w.queue(), []string{"pending 1 timeout"})
	})
}

func TestFR_NOTIF_04_K2_ADeletedTopicAndAFailingGroupIsTriedAgain(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	client := &deletedTopic{then: 500}
	incident := w.incident("wake")
	w.enqueue(w.telegramTopic(client), incident, "firing", 0)
	w.run(12*time.Second, time.Second)
	if len(client.sends) != 4 {
		t.Fatal(len(client.sends))
	}
	want(t, "row", w.queue(), []string{"pending 2 http_5xx (500)"})
}

func TestFR_NOTIF_04_K2_AChannelEditedDuringTheSecondSendIsNotToldAgain(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	client := &deletedTopic{then: 200}
	incident := w.incident("wake")
	w.enqueue(w.telegramTopic(client), incident, "firing", 0)
	client.during = sync.OnceFunc(func() {
		w.config("UPDATE notification_channels SET config_enc = x'00'")
	})
	w.step()
	w.run(time.Minute, time.Second)
	want(t, "row", w.queue(), []string{"sent 1 -"})
	want(t, "channel", []string{w.scalar(w.db.Hostwatch, "SELECT coalesce(last_error, '-') FROM notification_channels")}, []string{"-"})
}
