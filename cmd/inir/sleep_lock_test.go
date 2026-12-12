package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSleepLockHoldsUntilSecure(t *testing.T) {
	gone := errors.New("no shell")
	for name, test := range map[string]struct {
		answers  map[string][]string // per function, the last one repeats; "!" fails
		swaylock bool
		out      string
		code     int
		calls    string
	}{
		"already secure":      {answers: map[string][]string{"prepareSleep": {"secure"}}, out: "secure", calls: "prepareSleep"},
		"hyprlock":            {answers: map[string][]string{"prepareSleep": {"external"}}, out: "external", calls: "prepareSleep"},
		"waits for surfaces":  {answers: map[string][]string{"prepareSleep": {"pending"}, "status": {"pending", "secure"}}, out: "secure", calls: "prepareSleep status status"},
		"no shell, swaylock":  {answers: map[string][]string{"prepareSleep": {"!"}}, swaylock: true, out: "fallback", calls: "prepareSleep swaylock"},
		"lock loads late":     {answers: map[string][]string{"prepareSleep": {"!", "!", "secure"}}, out: "secure", calls: "prepareSleep swaylock start prepareSleep prepareSleep"},
		"nothing can lock":    {answers: map[string][]string{"prepareSleep": {"!"}}, code: 1},
		"never secure":        {answers: map[string][]string{"prepareSleep": {"pending"}, "status": {"pending"}}, code: 1},
		"swaylock takes over": {answers: map[string][]string{"prepareSleep": {"pending"}, "status": append(strings.Fields(strings.Repeat("pending ", 21)), "unlocked")}, swaylock: true, out: "fallback"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls []string
			var out, errOut bytes.Buffer
			var waited time.Duration
			code := sleepLock{
				call: func(function string) (string, error) {
					calls = append(calls, function)
					queue := test.answers[function]
					if len(queue) == 0 {
						return "", nil
					}
					if len(queue) > 1 {
						test.answers[function] = queue[1:]
					}
					if queue[0] == "!" {
						return "", gone
					}
					return queue[0], nil
				},
				fallback: func() bool { calls = append(calls, "swaylock"); return test.swaylock },
				start:    func() { calls = append(calls, "start") },
				sleep:    func(d time.Duration) { waited += d },
			}.run(&out, &errOut)
			if code != test.code || strings.TrimSpace(out.String()) != test.out || (code != 0) != (errOut.Len() > 0) {
				t.Fatalf("code %d, out %q, err %q, calls %v", code, out.String(), errOut.String(), calls)
			}
			if test.calls != "" && strings.Join(calls, " ") != test.calls {
				t.Fatalf("calls %v", calls)
			}
			if waited > 4500*time.Millisecond {
				t.Fatalf("outlives logind's inhibitor: %v", waited)
			}
		})
	}
}
