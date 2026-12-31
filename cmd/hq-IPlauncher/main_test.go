package main

import (
	"reflect"
	"testing"
)

func TestIsServerMode(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"-server"}, true},
		{[]string{"--server", "--control-port", "7001"}, true},
		{[]string{"-server=true", "-no-open"}, true},
		{[]string{"-no-open"}, false},
		{nil, false},
		{[]string{"--", "-server"}, false},
	}
	for _, tc := range cases {
		if got := isServerMode(tc.args); got != tc.want {
			t.Fatalf("isServerMode(%v) = %v，期望 %v", tc.args, got, tc.want)
		}
	}
}

func TestServerArgsFiltersDesktopFlags(t *testing.T) {
	got := serverArgs([]string{"-server", "-no-open", "--control-port", "7001", "--no-open=true", "-token", "abc"})
	want := []string{"--control-port", "7001", "-token", "abc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("serverArgs = %v，期望 %v", got, want)
	}
}
