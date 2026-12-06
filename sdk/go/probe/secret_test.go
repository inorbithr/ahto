package probe

import "testing"

func TestSecret(t *testing.T) {
	for name, want := range map[string]bool{
		"password": true, "DB_PASSWORD": true, "x-api-key": true, "X-Api-Key": true, "api_key": true,
		"apiKey": true, "Authorization": true, "Set-Cookie": true, "sessionId": true, "x-claude-code-session-id": true,
		"refresh_token": true, "TOKEN": true, "pass-word": true, "pwd": true, "privateKey": true,
		"Content-Type": false, "User-Agent": false, "model": false, "api": false, "key": false, "": false,
		"-token": true, "to": false, "ToKeN": true, "pa_": false,
		"TOKENé": true, "Été": false,
	} {
		if got := Secret(name); got != want {
			t.Errorf("Secret(%q) = %v, want %v", name, got, want)
		}
	}
}

func BenchmarkSecret(b *testing.B) {
	names := []string{"Content-Type", "X-Api-Key", "User-Agent", "Anthropic-Version", "Authorization", "Accept"}
	b.ReportAllocs()
	for i := range b.N {
		_ = Secret(names[i%len(names)])
	}
}
