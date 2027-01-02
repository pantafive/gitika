"""Runs a real Claude Code session on the made-up models: it watches a pull request through MCP, goes idle, and has to be
woken by the comment that follows, and by the next one after RESTART, a command that starts the app again.
usage: claude.py <forge port> <transcript> <claude command...>"""

import json
import os
import subprocess
import sys
import threading
import time
import urllib.request

port, transcript, claude = sys.argv[1], open(sys.argv[2], "w", encoding="utf-8"), sys.argv[3:]
forge = f"http://127.0.0.1:{port}"
session = subprocess.Popen(
    [*claude, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--allowedTools", "mcp__gitika__watch"],
    stdin=subprocess.PIPE, stdout=subprocess.PIPE, encoding="utf-8",
)
results, tools = [], []


def read():
    for line in session.stdout:
        transcript.write(line)
        transcript.flush()
        message = json.loads(line)
        if message.get("type") == "result":
            results.append(message.get("result"))
        if message.get("type") == "user":
            tools.append(json.dumps(message["message"]["content"]))


def wait(what, done, seconds):
    deadline = time.time() + seconds
    while not done():
        if time.time() > deadline or session.poll() is not None:
            sys.exit(f"FAILED: {what}; results={results} tools={tools}")
        time.sleep(0.2)
    print("ok:", what, flush=True)


threading.Thread(target=read, daemon=True).start()
text = f"watch {forge}/octo-org/rocket/pull/12"
session.stdin.write(json.dumps({"type": "user", "message": {"role": "user", "content": text}}) + "\n")
session.stdin.flush()
wait("the first turn ends", lambda: results, 60)
wait("the watch tool answered", lambda: any("rocket" in tool for tool in tools), 5)
# The app reads a baseline of the pull request on its first poll, ten seconds at most.
time.sleep(13)
urllib.request.urlopen(urllib.request.Request(f"{forge}/e2e/comment", b"")).read()
wait("the comment wakes the idle session", lambda: "I read the Gitika events." in results, 60)
if restart := os.environ.get("RESTART"):
    subprocess.run(restart, shell=True, check=True)
    before = len(results)
    urllib.request.urlopen(urllib.request.Request(f"{forge}/e2e/comment", b"")).read()
    wait("the comment after a restart of the app wakes it again", lambda: len(results) > before, 60)
session.stdin.close()
session.terminate()
