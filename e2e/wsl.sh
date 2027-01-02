#!/bin/bash
# Agents inside WSL, as a person has them: node from a version manager, which only an interactive shell finds, and hooks
# of their own. Runs as root inside a new distribution: e2e/wsl.sh
set -eu
useradd -m -s /bin/bash jane
printf '[user]\ndefault=jane\n' >>/etc/wsl.conf
su - jane -c 'set -e
mkdir ~/.node ~/.claude ~/.codex
version=$(curl -fsSL https://nodejs.org/dist/latest-v24.x/ | grep -o "node-v[0-9.]*-linux-x64.tar.gz" | head -n 1)
curl -fsSL "https://nodejs.org/dist/latest-v24.x/$version" | tar xz -C ~/.node --strip-components 1
echo "export PATH=\$HOME/.node/bin:\$PATH" >>~/.bashrc
PATH=$HOME/.node/bin:$PATH npm install -g @anthropic-ai/claude-code @openai/codex
echo "{\"hooks\":{\"Stop\":[{\"hooks\":[{\"type\":\"command\",\"command\":\"true of-the-person\"}]}]}}" | tee ~/.own-hooks.json ~/.claude/settings.json >~/.codex/hooks.json'
# Stands for the GitHub CLI, which asks for an account: every branch has the pull request of e2e/forge.py.
cat >/home/jane/.node/bin/gh <<'GH'
#!/bin/sh
echo '[{"url":"http://127.0.0.1:18081/octo-org/rocket/pull/12"}]'
GH
chmod +x /home/jane/.node/bin/gh
