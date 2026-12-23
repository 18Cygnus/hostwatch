package e2e

import (
	"math/rand/v2"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFR_HUB_12_H6_02_SIGTERMWhileTheHubIsBusyLosesNoAcknowledgedWrite(t *testing.T) {
	s := busy(t)
	w := s.w
	for round := range 15 {
		s.interrupt(syscall.SIGTERM, round)
		if code, took := w.end(syscall.Signal(0)); code != 0 || took >= 15*time.Second {
			t.Fatalf("round %d: exit %d after %v\n%s", round, code, took, tail(w.log.String(), 30))
		}
		if strings.Contains(w.log.String(), "did not close in time") || strings.Contains(w.log.String(), "did not finish in time") {
			t.Fatal(tail(w.log.String(), 30))
		}
		w.start()
		for _, a := range s.agents {
			a.reports(2 * time.Minute)
		}
	}
	for _, a := range s.agents {
		a.stop()
	}
	w.terminate()
	s.whole()
}

func TestFR_HUB_12_H6_02_SIGTERMAtEveryStageOfTheStartExitsAndTheNextStartWorks(t *testing.T) {
	listened := 0
	for round := range 20 {
		w := newWorld(t)
		if round%2 == 1 {
			w.start()
			w.terminate()
		}
		p := w.launch()
		wait := rand.N(150 * time.Millisecond)
		if round < 4 {
			wait = time.Duration(round) * time.Millisecond
		}
		time.Sleep(wait)
		p.cmd.Process.Signal(syscall.SIGTERM)
		since := time.Now()
		select {
		case <-p.exited:
		case <-time.After(15 * time.Second):
			p.cmd.Process.Kill()
			t.Fatalf("round %d: still running 15 s after SIGTERM sent %v after the start\n%s", round, wait, w.log.String())
		}
		status := p.cmd.ProcessState.Sys().(syscall.WaitStatus)
		said := len(p.answers) > 0
		if said {
			listened++
		}
		clean := status.Exited() && status.ExitStatus() == 0
		beforeTheHandler := status.Signaled() && status.Signal() == syscall.SIGTERM && !said
		if !clean && !beforeTheHandler {
			t.Fatalf("round %d after %v and %v: %v\n%s", round, wait, time.Since(since), p.cmd.ProcessState, w.log.String())
		}
		w.start()
		w.terminate()
		w.intact()
	}
	t.Logf("%d of 20 signals arrived after the hub was listening", listened)
}
