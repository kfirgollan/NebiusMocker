package config

import "testing"

func TestFromLookupLogging(t *testing.T) {
	t.Parallel()
	env := func(kv map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := kv[k]; return v, ok }
	}
	c, err := FromLookup(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Logging.MaxEntries != DefaultLoggingMaxEntries {
		t.Fatalf("default = %d", c.Logging.MaxEntries)
	}
	c, err = FromLookup(env(map[string]string{"NEBIUS_MOCKER_LOGGING_MAX_ENTRIES": "50"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Logging.MaxEntries != 50 {
		t.Fatalf("max entries = %d", c.Logging.MaxEntries)
	}
	for _, bad := range []string{"0", "-1", "x"} {
		if _, err := FromLookup(env(map[string]string{"NEBIUS_MOCKER_LOGGING_MAX_ENTRIES": bad})); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
