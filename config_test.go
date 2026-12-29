package main

import "testing"

func TestNormalizeBasePath(t *testing.T) {
	got, err := normalizeBasePath("myapp/")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/myapp" {
		t.Fatalf("got %q", got)
	}

	got, err = normalizeBasePath("/")
	if err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("root path should normalize to empty, got %q", got)
	}

	if _, err := normalizeBasePath(`/myapp"><script>`); err == nil {
		t.Fatal("expected invalid BASE_PATH to be rejected")
	}
}

func TestStripBasePath(t *testing.T) {
	cases := []struct {
		path, base, want string
	}{
		{"/myapp/assets/x.js", "/myapp", "/assets/x.js"},
		{"/myapp", "/myapp", "/"},
		{"/myapp/", "/myapp", "/"},
		{"/other", "/myapp", "/other"},
		{"/myapp", "", "/myapp"},
		{"/myapplication/x", "/myapp", "/myapplication/x"},
	}
	for _, tc := range cases {
		if got := stripBasePath(tc.path, tc.base); got != tc.want {
			t.Errorf("stripBasePath(%q, %q) = %q, want %q", tc.path, tc.base, got, tc.want)
		}
	}
}

func TestPathMatchesPrefix(t *testing.T) {
	if !pathMatchesPrefix("/api/v1", "/api") {
		t.Fatal("expected /api/v1 to match /api")
	}
	if pathMatchesPrefix("/apiary", "/api") {
		t.Fatal("/apiary should not match /api")
	}
	if !pathMatchesPrefix("/api", "/api") {
		t.Fatal("exact prefix should match")
	}
	if !pathMatchesPrefix("/api/v1", "/api/") {
		t.Fatal("trailing-slash prefix should still match descendants")
	}
	if !pathMatchesPrefix("/api", "/api/") {
		t.Fatal("trailing-slash prefix should match the path without the slash")
	}
}

func TestParsePassthroughPaths(t *testing.T) {
	got := parsePassthroughPaths("api, /static, /api/")
	if len(got) != 3 || got[0] != "/api" || got[1] != "/static" || got[2] != "/api" {
		t.Fatalf("got %#v", got)
	}
}

func TestParsePortAndBytes(t *testing.T) {
	if _, err := parsePort("8080"); err != nil {
		t.Fatal(err)
	}
	if _, err := parsePort("0"); err == nil {
		t.Fatal("expected port 0 to fail")
	}
	if _, err := parsePort("nope"); err == nil {
		t.Fatal("expected invalid port to fail")
	}
	if n, err := parsePositiveInt64("10485760"); err != nil || n != 10485760 {
		t.Fatalf("got %d %v", n, err)
	}
	if _, err := parsePositiveInt64("0"); err == nil {
		t.Fatal("expected 0 to fail")
	}
}

func TestParseBoolish(t *testing.T) {
	if parseBoolish("false") || parseBoolish("0") || parseBoolish("NO") {
		t.Fatal("expected falsey values")
	}
	if !parseBoolish("true") || !parseBoolish("1") {
		t.Fatal("expected truthy values")
	}
}
