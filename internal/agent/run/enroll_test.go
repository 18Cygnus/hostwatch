package run

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	waitingSecret = "hwa_TESTTESTTESTTESTTESTTESTTESTTESTTESTTESTTES"
	savedSecret   = "hwa_SAVEDSAVEDSAVEDSAVEDSAVEDSAVEDSAVEDSAVEDSAV"
)

func savedEarlier(t *testing.T) *rig {
	r := enrolled(t)
	err := creds.Save(r.opts.CredsFile, creds.Credentials{Version: 1, HubURL: hubURL, HostID: "hst_OLD", AgentSecret: savedSecret, Name: "app"})
	if err != nil {
		t.Fatal(err)
	}
	r.hub.accepted[savedSecret] = true
	r.opts.HubURL, r.opts.Token = hubURL, token
	r.idempotent()
	return r
}

func once(t *testing.T) *rig {
	r := newRig(t)
	r.opts.HubURL, r.opts.Token = hubURL, token
	r.idempotent()
	return r
}

func (r *rig) idempotent() {
	var secrets []string
	ids := map[string]string{}
	r.hub.enrolled = func(res *proto.EnrollResponse) {
		r.hub.mu.Lock()
		defer r.hub.mu.Unlock()
		secret := string(r.hub.enrolls[len(r.hub.enrolls)-1].AgentSecret)
		if !slices.Contains(secrets, secret) {
			secrets = append(secrets, secret)
			ids[secret] = "hst_NEW" + strconv.Itoa(len(secrets))
		}
		res.HostID, res.AgentSecret = ids[secret], secret
		r.hub.accepted[secret] = true
	}
}

func (r *rig) hosts() int {
	seen := map[proto.Secret]bool{}
	for _, req := range r.hub.enrolls {
		seen[req.AgentSecret] = true
	}
	return len(seen)
}

func (r *rig) lose(first int) {
	calls := 0
	r.hub.enroll = func() reply {
		calls++
		return reply{status: 201, lose: calls <= first}
	}
}

func (r *rig) credentials() creds.Credentials {
	r.Helper()
	c, err := creds.Read(r.opts.CredsFile)
	if err != nil {
		r.Fatal(err)
	}
	return c
}

func (r *rig) pending() (creds.Pending, bool) {
	r.Helper()
	p, err := creds.ReadPending(creds.PendingPath(r.opts.CredsFile))
	if os.IsNotExist(err) {
		return p, false
	}
	if err != nil {
		r.Fatal(err)
	}
	return p, true
}

func (r *rig) propose(hub, secret string) {
	r.Helper()
	if !proto.Secret(secret).Valid() {
		r.Fatal("not a secret the agent would reuse: ", secret)
	}
	if err := creds.SavePending(creds.PendingPath(r.opts.CredsFile), creds.Pending{HubURL: hub, AgentSecret: proto.Secret(secret)}); err != nil {
		r.Fatal(err)
	}
}

func TestFR_AGENT_02_E1_02_TheSecretIsOnDiskBeforeTheFirstPostAndGoneAfterTheCredentials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		var seen creds.Pending
		var mode os.FileMode
		r.hub.enroll = func() reply {
			seen, _ = r.pending()
			if info, err := os.Stat(creds.PendingPath(r.opts.CredsFile)); err == nil {
				mode = info.Mode()
			}
			return reply{status: 201}
		}
		if err := Enroll(t.Context(), r.opts, false); err != nil {
			t.Fatal(err)
		}
		sent := r.hub.enrolls[0].AgentSecret
		if !sent.Valid() || seen.AgentSecret != sent || seen.HubURL != hubURL || mode != 0o600 {
			t.Fatal(sent.Valid(), seen, mode)
		}
		if _, left := r.pending(); left || r.credentials().AgentSecret != string(sent) {
			t.Fatal("the pending secret stays, or the credentials hold another one")
		}
		if text := r.logs.String() + r.out.String(); strings.Contains(text, string(sent)) || strings.Contains(text, "level=WARN") {
			t.Fatal(text)
		}
	})
}

func TestFR_AGENT_02_E1_01_LostRepliesAreRetriedWithTheSameSecret(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		r.lose(3)
		if err := Enroll(t.Context(), r.opts, false); err != nil {
			t.Fatal(err)
		}
		if len(r.hub.enrolls) != 4 || r.hosts() != 1 {
			t.Fatal(len(r.hub.enrolls), r.hosts())
		}
	})
}

func TestFR_AGENT_02_E1_02_ARestartedEnrollmentProposesTheSameSecret(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		r.lose(1 + enrollRetries)
		exit(t, Enroll(t.Context(), r.opts, false), ExitUnavailable)
		if _, left := r.pending(); !left {
			t.Fatal("the secret was not kept")
		}
		r.opts.HubURL = "https://EXAMPLE.com:443/"
		r.start()
		r.sleep(time.Minute)
		r.stop()
		if r.hosts() != 1 || r.credentials().HostID != "hst_NEW1" {
			t.Fatal(r.hosts(), r.credentials())
		}
		if attempts := r.hub.attempts(); len(attempts) == 0 || attempts[0].secret != r.credentials().AgentSecret {
			t.Fatal("the agent is not online", len(attempts))
		}
		if _, left := r.pending(); left {
			t.Fatal("the pending secret stays")
		}
	})
}

func TestFR_AGENT_02_E1_02_ALeftoverOfAFinishedEnrollmentIsRemovedAtStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := savedEarlier(t)
		r.propose(hubURL, savedSecret)
		r.start()
		r.stop()
		if _, left := r.pending(); left {
			t.Fatal("the pending secret stays")
		}
		r.propose(hubURL, waitingSecret)
		r.start()
		r.stop()
		if p, left := r.pending(); !left || p.AgentSecret != waitingSecret {
			t.Fatal("an unfinished forced enrollment was thrown away", p, left)
		}
	})
}

func TestFR_AGENT_02_E1_10_ForceMakesANewIdentityAndAnInterruptedForceMakesOnlyOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := savedEarlier(t)
		r.lose(1 + enrollRetries)
		exit(t, Enroll(t.Context(), r.opts, true), ExitUnavailable)
		if r.hub.enrolls[0].AgentSecret == savedSecret || r.credentials().AgentSecret != savedSecret {
			t.Fatal("force kept the old identity")
		}
		if err := Enroll(t.Context(), r.opts, true); err != nil {
			t.Fatal(err)
		}
		if r.hosts() != 1 || r.credentials().HostID != "hst_NEW1" || r.credentials().AgentSecret == savedSecret {
			t.Fatal(r.hosts(), r.credentials())
		}
		if err := Enroll(t.Context(), r.opts, true); err != nil || r.hosts() != 2 {
			t.Fatal(err, r.hosts())
		}
	})
}

func TestFR_AGENT_02_E1_02_ForceAfterTheCredentialsWereSavedStillMakesANewSecret(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := savedEarlier(t)
		r.propose(hubURL, savedSecret)
		if err := Enroll(t.Context(), r.opts, true); err != nil || r.hub.enrolls[0].AgentSecret == savedSecret {
			t.Fatal(err)
		}
	})
}

func TestFR_AGENT_02_E1_02_ASecretIsNeverOfferedToAnotherHub(t *testing.T) {
	for first, second := range map[string]string{
		"https://example.com":        "https://other.example.com",
		"https://example.com:8443":   "https://example.com",
		"https://example.com/hub-a":  "https://example.com/hub-b",
		"http://example.com":         "https://example.com",
		"https://example.com:80":     "https://example.com",
		"http://example.com:443":     "http://example.com",
		"https://[2001:db8::1]:8443": "https://[2001:db8::2]:8443",
	} {
		if hubKey(first) == hubKey(second) {
			t.Error(first, second)
		}
	}
	for first, second := range map[string]string{
		"https://example.com":       "HTTPS://Example.COM:443/",
		"http://example.com":        "http://example.com:80",
		"https://example.com/hub/":  "https://example.com/hub",
		"https://[2001:DB8::1]:443": "https://[2001:db8::1]",
	} {
		if hubKey(first) != hubKey(second) {
			t.Error(first, second, hubKey(first), hubKey(second))
		}
	}
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		r.propose("https://other.example.com", waitingSecret)
		if err := Enroll(t.Context(), r.opts, false); err != nil || r.hub.enrolls[0].AgentSecret == waitingSecret {
			t.Fatal(err)
		}
	})
}

func TestFR_AGENT_02_E1_02_ADamagedPendingFileIsReplaced(t *testing.T) {
	for _, content := range []string{"", "{", `{"hub_url":"https://example.com","agent_secret":"short"}`, `{"hub_url":"https://example.com"}`} {
		synctest.Test(t, func(t *testing.T) {
			r := once(t)
			path := creds.PendingPath(r.opts.CredsFile)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := Enroll(t.Context(), r.opts, false); err != nil || !r.hub.enrolls[0].AgentSecret.Valid() {
				t.Fatal(content, err)
			}
		})
	}
}

func TestFR_AGENT_02_E1_09_AFolderThatCannotHoldTheSecretStopsBeforeThePost(t *testing.T) {
	for name, block := range map[string]func(path string) error{
		"a read error": func(path string) error {
			return errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.Symlink(path, path))
		},
		"a directory": func(path string) error { return os.MkdirAll(path, 0o700) },
		"unwritable":  func(path string) error { return os.MkdirAll(filepath.Join(path+".tmp", "full"), 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := once(t)
				if err := block(creds.PendingPath(r.opts.CredsFile)); err != nil {
					t.Fatal(err)
				}
				for range 20 {
					err := Enroll(t.Context(), r.opts, false)
					exit(t, err, ExitWrite)
					if !strings.Contains(err.Error(), "no host was created") {
						t.Fatal(err)
					}
				}
				if len(r.hub.enrolls) != 0 {
					t.Fatal("the hub was asked", len(r.hub.enrolls))
				}
			})
		})
	}
}

func TestFR_AGENT_02_E1_07_AHubThatIgnoresTheFieldStillEnrollsAndSaysSo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.opts.HubURL, r.opts.Token = hubURL, token
		if err := Enroll(t.Context(), r.opts, false); err != nil {
			t.Fatal(err)
		}
		if r.credentials().AgentSecret != newSecret {
			t.Fatal("the hub's secret is the one that works")
		}
		if _, left := r.pending(); left || !strings.Contains(r.logs.String(), "level=WARN") || !strings.Contains(r.logs.String(), "older than this agent") {
			t.Fatal(left, r.logs)
		}
	})
}

func TestFR_AGENT_02_FR_AGENT_09_E1_07_ARefusalNamesTheVersionTheHubMayNotKnow(t *testing.T) {
	for _, status := range []int{400, 422} {
		synctest.Test(t, func(t *testing.T) {
			r := once(t)
			r.hub.enroll = func() reply { return reply{status: status, code: "bad_request"} }
			err := Enroll(t.Context(), r.opts, false)
			exit(t, err, 1)
			for _, want := range []string{"older than this agent (" + version.Version + ")", "update the hub", "req_TEST", strconv.Itoa(status)} {
				if !strings.Contains(err.Error(), want) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestFR_AGENT_02_E1_10_OneInterruptSaysTheHubIsStillBeingAwaited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		r.hub.enroll = func() reply { return reply{status: 201, delay: 20 * time.Second} }
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- Enroll(ctx, r.opts, false) }()
		r.sleep(time.Second)
		const line = `level=WARN msg="waiting for the hub to answer`
		if strings.Contains(r.logs.String(), line) {
			t.Fatal("said before any interrupt")
		}
		cancel()
		r.sleep(time.Second)
		if strings.Count(r.logs.String(), line) != 1 || len(done) != 0 {
			t.Fatal(len(done), r.logs)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestFR_AGENT_02_E1_10_NothingIsSaidAboutWaitingBetweenTwoAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		r.hub.enroll = func() reply { return reply{status: 503} }
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- Enroll(ctx, r.opts, false) }()
		r.sleep(100 * time.Millisecond)
		cancel()
		exit(t, <-done, ExitUnavailable)
		synctest.Wait()
		if strings.Contains(r.logs.String(), "waiting for the hub to answer") {
			t.Fatal(r.logs)
		}
	})
}

func TestFR_AGENT_03_E1_02_CredentialsThatWereNotSavedKeepTheSecret(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		old := save
		t.Cleanup(func() { save = old })
		save = func(string, creds.Credentials) error { return os.ErrPermission }
		err := Enroll(t.Context(), r.opts, false)
		exit(t, err, ExitWrite)
		if !strings.Contains(err.Error(), "same command again") || strings.Contains(err.Error(), "Delete the host") {
			t.Fatal(err)
		}
		save = old
		if err := Enroll(t.Context(), r.opts, false); err != nil || r.hosts() != 1 || r.credentials().HostID != "hst_NEW1" {
			t.Fatal(err, r.hosts())
		}
	})
}

func TestFR_AGENT_03_E1_02_CredentialsThatMayNotSurviveAPowerCutKeepTheSecret(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		old := save
		t.Cleanup(func() { save = old })
		save = func(path string, c creds.Credentials) error {
			if err := old(path, c); err != nil {
				return err
			}
			return os.ErrPermission
		}
		if err := Enroll(t.Context(), r.opts, false); err != nil {
			t.Fatal(err)
		}
		if p, left := r.pending(); !left || string(p.AgentSecret) != r.credentials().AgentSecret {
			t.Fatal(left, p)
		}
	})
}

func TestFR_AGENT_02_E1_02_ACopyOfAMachineThatNeverEnrolledMakesItsOwnSecret(t *testing.T) {
	const here, there = "c0ffee00c0ffee00c0ffee00c0ffee00", "f00dbabef00dbabef00dbabef00dbabe"
	for _, c := range []struct {
		first, second string
		same          bool
	}{{here, here, true}, {here, there, false}, {"", "", true}, {"", there, false}, {here, "", false}} {
		synctest.Test(t, func(t *testing.T) {
			r := once(t)
			r.hub.enroll = func() reply { return reply{status: 401, code: "invalid_credentials"} }
			r.source.machine = c.first
			exit(t, Enroll(t.Context(), r.opts, false), 1)
			r.source.machine = c.second
			exit(t, Enroll(t.Context(), r.opts, false), 1)
			if got := r.hub.enrolls[0].AgentSecret == r.hub.enrolls[1].AgentSecret; got != c.same {
				t.Fatalf("machine %q then %q: same secret %t", c.first, c.second, got)
			}
			said := r.logs.String() + r.out.String() + string(sent(t, r.hub.enrolls))
			if strings.Contains(said, here) || strings.Contains(said, there) {
				t.Fatal("the machine id left the pending file: ", said)
			}
		})
	}
}

func sent(t *testing.T, requests []proto.EnrollRequest) []byte {
	t.Helper()
	data, err := json.Marshal(requests)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestFR_AGENT_02_E1_02_APendingFileTheAgentMayNotReadIsReplaced(t *testing.T) {
	old := readPending
	t.Cleanup(func() { readPending = old })
	readPending = func(path string) (creds.Pending, error) {
		return creds.Pending{}, &fs.PathError{Op: "open", Path: path, Err: syscall.EACCES}
	}
	synctest.Test(t, func(t *testing.T) {
		r := once(t)
		r.propose(hubURL, waitingSecret)
		if err := Enroll(t.Context(), r.opts, false); err != nil {
			t.Fatal(err)
		}
		if sent := r.hub.enrolls[0].AgentSecret; !sent.Valid() || sent == waitingSecret {
			t.Fatal(sent)
		}
		if _, left := r.pending(); left {
			t.Fatal("the replaced file stays")
		}
	})
}
