package deploy

import (
	_ "embed"
	"strings"
)

//go:embed install.sh
var installScript string

//go:embed docker/compose.agent.yaml
var agentCompose string

func InstallScript(hubURL, version string) string {
	quoted := func(s string) string { return strings.ReplaceAll(s, "'", `'\''`) }
	return fill(installScript, quoted(hubURL), quoted(version), "")
}

func AgentCompose(hubURL, version, token string) string {
	quoted := func(s string) string { return strings.NewReplacer("'", "''", "$", "$$").Replace(s) }
	out := fill(agentCompose, quoted(hubURL), quoted(version), quoted(token))
	if strings.HasPrefix(hubURL, "http://") {
		out = strings.Replace(out, "environment:\n", "environment:\n      HW_ALLOW_INSECURE_HTTP: '1'\n", 1)
	}
	return out
}

func fill(template, hubURL, version, token string) string {
	return strings.NewReplacer("__HOSTWATCH_HUB_URL__", hubURL, "__HOSTWATCH_VERSION__", version, "__HOSTWATCH_TOKEN__", token).Replace(template)
}
