package config

import "testing"

func TestIsLoopbackAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:9090": true, "localhost:9090": true, "[::1]:9090": true, "127.5.5.5:1": true,
		"0.0.0.0:9090": false, "10.0.0.5:9090": false, ":9090": false, "[::]:9090": false, "example.com:9090": false,
		"127.0.0.1": false, "127.0.0.1:0": false, "127.0.0.1:70000": false, "127.0.0.1:abc": false, "": false,
	} {
		if got := IsLoopbackAddr(addr); got != want {
			t.Errorf("%q: got %v want %v", addr, got, want)
		}
	}
}
