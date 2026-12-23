if (DEMO) hubRequest = async (method, path) => {
  if (path.startsWith('/groups')) return {items: ['Production', 'Edge', 'Internal'].map(name => ({id: name, name, is_system: false}))};
  if (path.startsWith('/tags')) return {items: []};
  const token = {id: 'demo', status: 'active', expires_at: new Date(Date.now() + 3600e3).toISOString(), use_count: 0, hosts: []};
  if (method !== 'POST') return token;
  const hub = 'https://hub.example.net', secret = 'hwe_DEMODEMODEMO';
  return {token, install: {hub_url: hub,
    one_liner: `curl -fsSL ${hub}/install.sh | sudo sh -s -- --token ${secret}`,
    docker_compose: `services:\n  hostwatch-agent:\n    image: ghcr.io/18cygnus/hostwatch-agent:0.1.0\n    network_mode: host\n    restart: unless-stopped\n    environment:\n      HW_HUB_URL: ${hub}\n      HW_TOKEN: ${secret}`}};
};
