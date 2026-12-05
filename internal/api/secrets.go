package api

import (
	"net/url"
	"sort"
	"strings"
)

func (c Config) Redactor() func(string) string {
	var secrets []string
	for _, token := range []string{c.GitlabToken, c.RedmineAPIKey, c.fileTokens[0], c.fileTokens[1]} {
		if token != "" {
			secrets = append(secrets, token, url.QueryEscape(token), url.PathEscape(token))
		}
	}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	pairs := make([]string, 0, len(secrets)*2)
	for _, secret := range secrets {
		pairs = append(pairs, secret, "[redacted]")
	}
	return strings.NewReplacer(pairs...).Replace
}
