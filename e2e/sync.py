"""Asks the MCP server that Claude Code has to watch the pull request of a repository, from folders with awkward names. Runs
where that Claude Code does, and git has to be run there for it, in exactly that folder.
usage: sync.py <pull request>"""

import json
import os
import pathlib
import subprocess
import sys
import tempfile
import uuid

pull_request = sys.argv[1]
server = json.loads(pathlib.Path("~/.claude.json").expanduser().read_text())["mcpServers"]["gitika"]
base = pathlib.Path(tempfile.mkdtemp())
for name in ("with a space", 'quote" -e touch options-were-read "'):
    folder = base / name
    folder.mkdir()
    for arguments in (
        ["init", "--quiet", "--initial-branch=valve"],
        ["-c", "user.name=jane-doe", "-c", "user.email=jane-doe@users.noreply.github.com", "commit", "--quiet", "--allow-empty", "-m", "fix valve"],
        ["remote", "add", "origin", "https://github.com/octo-org/rocket.git"],
    ):
        subprocess.run(["git", *arguments], cwd=folder, check=True)
    session = subprocess.Popen(
        [server["command"], *server["args"]], env=os.environ | {"CLAUDE_CODE_SESSION_ID": str(uuid.uuid4())},
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, encoding="utf-8",
    )

    def ask(number, method, **parameters):
        session.stdin.write(json.dumps({"jsonrpc": "2.0", "id": number, "method": method, "params": parameters}) + "\n")
        session.stdin.flush()
        for line in session.stdout:
            if line.strip() and (message := json.loads(line)).get("id") == number:
                return json.dumps(message)
        sys.exit(f"FAILED: the server ended before it answered {method}")

    ask(1, "initialize", protocolVersion="2025-06-18", capabilities={}, clientInfo={"name": "claude-code", "version": "1"})
    answer = ask(2, "tools/call", name="sync_context", arguments={"cwd": str(folder)})
    if f"Automatically watching {pull_request}" not in answer:
        sys.exit(f"FAILED: the pull request of the folder {name} is watched; {answer}")
    print(f"ok: the pull request of the folder {name} is watched", flush=True)
    session.terminate()
