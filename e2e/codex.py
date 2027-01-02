"""Runs a real Codex session on the made-up models, through the app server that its window and its editors use: it watches
a pull request through MCP, goes idle, and the comment that follows has to start its next turn.
usage: codex.py <forge port> <transcript> <codex command...>"""

import json
import os
import subprocess
import sys
import threading
import time
import urllib.request

port, transcript, codex = sys.argv[1], open(sys.argv[2], "w", encoding="utf-8"), sys.argv[3:]
forge = f"http://127.0.0.1:{port}"
settings = {
    "model_provider": '"e2e"', "model": '"e2e"',
    "model_providers.e2e.name": '"e2e"', "model_providers.e2e.base_url": '"http://127.0.0.1:18080/v1"',
    "model_providers.e2e.wire_api": '"responses"',
}
overrides = [word for name, value in settings.items() for word in ("-c", f"{name}={value}")]
session = subprocess.Popen([*codex, *overrides, "app-server"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, encoding="utf-8")
messages = []


def read():
    for line in session.stdout:
        transcript.write(line)
        transcript.flush()
        messages.append(json.loads(line))


def send(**message):
    session.stdin.write(json.dumps(message) + "\n")
    session.stdin.flush()


def wait(what, find, seconds):
    deadline = time.time() + seconds
    while True:
        for message in list(messages):
            if found := find(message):
                print("ok:", what, flush=True)
                return found
        if time.time() > deadline or session.poll() is not None:
            sys.exit(f"FAILED: {what}")
        time.sleep(0.2)


def finished(count):
    return lambda _: len([m for m in messages if m.get("method") == "turn/completed"]) >= count


threading.Thread(target=read, daemon=True).start()
send(id=1, method="initialize", params={"clientInfo": {"name": "e2e", "title": "e2e", "version": "1"}, "capabilities": {"experimentalApi": True}})
wait("Codex starts", lambda m: m.get("id") == 1 and "result" in m, 60)
send(method="initialized")
# A person approves the hooks once in /hooks, which sends the same two requests.
send(id=4, method="hooks/list", params={"cwds": ["/" if codex[0] == "wsl.exe" else os.getcwd()]})
hooks = wait("Codex lists the hooks", lambda m: m.get("id") == 4 and m["result"]["data"][0]["hooks"], 30)
trusted = {hook["key"]: {"trusted_hash": hook["currentHash"]} for hook in hooks}
send(id=5, method="config/batchWrite", params={"edits": [{"keyPath": "hooks.state", "value": trusted, "mergeStrategy": "upsert"}], "reloadUserConfig": True})
wait("the hooks are approved", lambda m: m.get("id") == 5 and "result" in m, 30)
send(id=2, method="thread/start", params={"approvalPolicy": "never", "sandbox": "danger-full-access"})
thread = wait("a session starts", lambda m: m.get("id") == 2 and m["result"]["thread"]["id"], 60)
text = f"watch {forge}/octo-org/rocket/pull/12"
send(id=3, method="turn/start", params={"threadId": thread, "input": [{"type": "text", "text": text}]})
wait("the first turn ends", finished(1), 90)
wait("the watch tool answered", lambda m: m.get("method") == "item/completed" and m["params"]["item"]["type"] == "mcpToolCall" and "rocket" in json.dumps(m["params"]["item"].get("result")), 5)
# The app reads a baseline of the pull request on its first poll, ten seconds at most.
time.sleep(13)
urllib.request.urlopen(urllib.request.Request(f"{forge}/e2e/comment", b"")).read()
wait("the comment starts a turn of the idle session", finished(2), 60)
wait("the turn reads the comment", lambda m: m.get("method") == "item/completed" and m["params"]["item"].get("text") == "I read the Gitika events.", 5)
session.terminate()
