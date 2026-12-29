"""A made-up model API for the end-to-end run, Anthropic's and OpenAI's: every turn answers with one short text."""

import json
import re
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_POST(self):
        length = int(self.headers.get("Content-Length", 0))
        request = json.loads(self.rfile.read(length) or b"{}")
        if self.path.startswith("/v1/messages/count_tokens"):
            return self.reply("application/json", json.dumps({"input_tokens": 10}).encode())
        text = answer(request)
        if self.path.startswith("/v1/responses"):
            return self.reply_events(responses(request, text))
        if not self.path.startswith("/v1/messages"):
            return self.reply("application/json", b"{}")
        message = {
            "id": "msg_e2e", "type": "message", "role": "assistant", "model": request.get("model", "e2e"),
            "content": [], "stop_reason": None, "stop_sequence": None,
            "usage": {"input_tokens": 10, "output_tokens": 1},
        }
        if not request.get("stream"):
            message |= {"content": [{"type": "text", "text": text}], "stop_reason": "end_turn"}
            return self.reply("application/json", json.dumps(message).encode())
        block, delta, reason = {"type": "text", "text": ""}, {"type": "text_delta", "text": text}, "end_turn"
        if url := watched(request):
            block = {"type": "tool_use", "id": "toolu_e2e", "name": "mcp__gitika__watch", "input": {}}
            delta, reason = {"type": "input_json_delta", "partial_json": json.dumps({"urls": [url]})}, "tool_use"
        events = [
            {"type": "message_start", "message": message},
            {"type": "content_block_start", "index": 0, "content_block": block},
            {"type": "content_block_delta", "index": 0, "delta": delta},
            {"type": "content_block_stop", "index": 0},
            {"type": "message_delta", "delta": {"stop_reason": reason, "stop_sequence": None}, "usage": {"output_tokens": 5}},
            {"type": "message_stop"},
        ]
        self.reply_events(events)

    def do_GET(self):
        self.reply("application/json", b"{}")

    do_HEAD = do_GET

    def reply_events(self, events):
        body = "".join(f"event: {event['type']}\ndata: {json.dumps(event)}\n\n" for event in events)
        self.reply("text/event-stream", body.encode())

    def reply(self, content_type, body):
        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def log_message(self, *_):
        pass


def watched(request):
    """The URL the person asked the agent to watch, until the tool has answered."""
    said = json.dumps(request.get("messages") or request.get("input"))
    asked = re.findall(r"watch (http[^\s\"\\]+)", said)
    return asked[0] if asked and "toolu_e2e" not in said and '"mcp__gitika' in json.dumps(request.get("tools")) else None


def responses(request, text):
    item = {
        "id": "msg_e2e", "type": "message", "role": "assistant", "status": "completed",
        "content": [{"type": "output_text", "text": text, "annotations": []}],
    }
    if url := watched(request):
        item = {"id": "fc_e2e", "type": "function_call", "call_id": "toolu_e2e", "status": "completed", "arguments": json.dumps({"urls": [url]})}
        groups = [tool["name"] for tool in request["tools"] if tool.get("type") == "namespace" and "gitika" in tool["name"]]
        item |= {"name": "watch", "namespace": groups[0]} if groups else {"name": "mcp__gitika__watch"}
    usage = {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}
    return [
        {"type": "response.created", "response": {"id": "resp_e2e"}},
        {"type": "response.output_item.done", "output_index": 0, "item": item},
        {"type": "response.completed", "response": {"id": "resp_e2e", "output": [item], "usage": usage}},
    ]


def answer(request):
    """Says whether Gitika's events reached the model."""
    said = json.dumps(request.get("messages") or request.get("input"))
    return "I read the Gitika events." if re.search(r"gitika-events-\w{6}", said) else "Ready."


ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
