package media

import (
	"errors"
	"slices"
	"testing"
)

func TestManualLoopbackProxy(t *testing.T) {
	const server = "http=127.0.0.1:7890;https=[::1]:8080"
	for _, tc := range []struct{ bypass, want string }{
		{"", "localhost;127.*;[::1];<local>"},
		{"  *.corp ; ;127.0.0.1;*.CORP;", "*.corp;127.0.0.1;localhost;127.*;[::1];<local>"},
		{"LocalHost;127.* [::1];<LOCAL>;localhost;10.*", "LocalHost;127.*;[::1];<LOCAL>;10.*"},
	} {
		got := manualLoopbackProxy(server, tc.bypass, "", false)
		if got.server != server || got.bypass != tc.want {
			t.Errorf("bypass %q: got %+v, want server unchanged and bypass %q", tc.bypass, got, tc.want)
		}
		if twice := manualLoopbackProxy(server, got.bypass, "", false); twice != got {
			t.Errorf("merging %q twice gave %+v", tc.bypass, twice)
		}
	}
}

func TestLoopbackProxyChanges(t *testing.T) {
	var state loopbackProxyState
	var calls []loopbackProxyConfig
	apply := func(c loopbackProxyConfig) error {
		calls = append(calls, c)
		return nil
	}
	var off loopbackProxyConfig
	first := manualLoopbackProxy("127.0.0.1:7890", "127.*", "", false)
	second := manualLoopbackProxy("127.0.0.1:7891", "127.*", "", false)
	changed := manualLoopbackProxy(second.server, "*.corp", "", false)
	pac := manualLoopbackProxy(second.server, "", "http://proxy.corp/config.pac", false)
	wpad := manualLoopbackProxy(second.server, "", "", true)
	direct := manualLoopbackProxy("", "*.corp", "", false)
	for _, current := range []loopbackProxyConfig{direct, pac, wpad, first, first, second, changed, pac, pac, second, wpad, second, direct, direct} {
		if err := state.sync(func() (loopbackProxyConfig, error) { return current, nil }, apply); err != nil {
			t.Fatal(err)
		}
	}
	want := []loopbackProxyConfig{first, second, changed, off, second, off, second, off}
	if !slices.Equal(calls, want) {
		t.Fatalf("applied %+v, want %+v", calls, want)
	}
}

func TestLoopbackProxyRecovery(t *testing.T) {
	var state loopbackProxyState
	manual := manualLoopbackProxy("127.0.0.1:7890", "", "", false)
	var active, off loopbackProxyConfig
	var readErr, applyErr error
	read := func() (loopbackProxyConfig, error) { return manual, readErr }
	apply := func(c loopbackProxyConfig) error {
		if applyErr != nil {
			err := applyErr
			applyErr = nil
			if c != off {
				active.server = c.server // A failed setting may have partially applied.
			}
			return err
		}
		active = c
		return nil
	}
	check := func(want loopbackProxyConfig, wantErr error) {
		t.Helper()
		err := state.sync(read, apply)
		if !errors.Is(err, wantErr) || active != want {
			t.Fatalf("active %+v, error %v, want %+v, %v", active, err, want, wantErr)
		}
	}
	applyErr = errors.New("set failed")
	check(off, applyErr)
	check(manual, nil)
	readErr = errors.New("read failed")
	applyErr = errors.New("reset failed")
	check(manual, applyErr)
	check(off, readErr)
	readErr = nil
	check(manual, nil)
}
