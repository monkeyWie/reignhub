// Package delegation binds managed Agent subprocesses to their local session.
package delegation

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
)

const Environment = "REIGNHUB_AGENT_ORIGIN"

var key = []byte(rand.Text())

func Origin(agent, session string) string {
	if session == "" {
		return ""
	}
	b, _ := json.Marshal([2]string{agent, session})
	mac := hmac.New(sha256.New, key)
	mac.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func Resolve(token string) (string, string) {
	body, _, ok := strings.Cut(token, ".")
	var ids [2]string
	b, err := base64.RawURLEncoding.DecodeString(body)
	if !ok || err != nil || json.Unmarshal(b, &ids) != nil || !hmac.Equal([]byte(token), []byte(Origin(ids[0], ids[1]))) {
		return "", ""
	}
	return ids[0], ids[1]
}
