package hub

import (
	"context"
	"testing"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_NOTIF_04_09_TheRunningHubSendsWhatIsQueued(t *testing.T) {
	o, logs := options(t)
	r := serveHub(t, o)
	admin := setUp(t, r, logs, r.url)
	created := send(t, r, "POST", "/api/v1/channels", `{"name":"nowhere","type":"ntfy","config":{"base_url":"http://ntfy.invalid"}}`, admin.header())
	id, _ := created.body["id"].(string)
	if created.status != 201 {
		t.Fatal(created.status, created.raw)
	}
	r.shutdown(t)
	db := openAt(t, o.Config.DataDir)
	now := time.Now()
	if err := db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return storemetrics.Enqueue(context.Background(), tx, storemetrics.Notice{Kind: "digest", ChannelID: id,
			Payload: []byte(`{"event":"digest","urgency":"today","title":"1 alert"}`), Created: now, NotBefore: now})
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	r = serveHub(t, o)
	admin = sessionOf(t, send(t, r, "POST", "/api/v1/auth/login", adminLogin, nil), 200)
	deadline := time.Now().Add(15 * time.Second)
	for {
		got := send(t, r, "GET", "/api/v1/channels/"+id, "", admin.header())
		if failure, _ := got.body["last_error"].(string); failure == "dns_failed" || failure == "timeout" {
			break
		} else if failure != "" || time.Now().After(deadline) {
			t.Fatal(got.status, got.raw)
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.shutdown(t)
}
