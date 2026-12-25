"""Drives the app's window on Linux through the accessibility tree. usage: window.py account <forge> | restarted | connect"""

import subprocess
import sys
import time

import gi

gi.require_version("Atspi", "2.0")
from gi.repository import Atspi  # noqa: E402


def nodes(node):
    yield node
    for index in range(node.get_child_count()):
        if child := node.get_child_at_index(index):
            yield from nodes(child)


def find(name, roles=None, seconds=20):
    deadline = time.time() + seconds
    while time.time() < deadline:
        for app in list(nodes_of_gitika()):
            for node in nodes(app):
                try:
                    if name in (node.get_name() or "") and (roles is None or node.get_role_name() in roles):
                        return node
                except gi.repository.GLib.Error:
                    pass
        time.sleep(0.3)
    for app in nodes_of_gitika():
        for node in nodes(app):
            print(node.get_role_name(), repr(node.get_name()))
    sys.exit(f"FAILED: no {name!r} in the window")


def nodes_of_gitika():
    desktop = Atspi.get_desktop(0)
    for index in range(desktop.get_child_count()):
        app = desktop.get_child_at_index(index)
        if app and "gitika" in (app.get_name() or "").lower() or app and "webkit" in (app.get_name() or "").lower():
            yield app


BUTTON = ("button", "push button", "toggle button")
FIELD = ("text", "entry", "password text")


def press(name, roles=BUTTON):
    find(name, roles).do_action(0)
    print("pressed", name, flush=True)


def fill(name, text):
    find(name, FIELD).grab_focus()
    time.sleep(0.3)
    subprocess.run(["xdotool", "type", "--delay", "15", text], check=True)


def tab(name):
    press(name, ("radio button",))


def account(forge):
    tab("Settings")
    press("Add account")
    press("Use a token instead")
    fill("Server", forge)
    fill("Personal access token", "ghp-example")
    picture("window-add-account")
    press("Add")


def picture(name):
    subprocess.run(["import", "-window", "root", f"{sys.argv[1]}/{name}.png"], check=True)


folder, step, *arguments = sys.argv[1:]
if step == "account":
    account(*arguments)
    find("jane-doe")
    time.sleep(1)
    picture("window-account")
    tab("Events")
    find("Launch aborts at T-1")
    picture("window-events")
elif step == "refused":
    account(*arguments)
    time.sleep(8)
    picture("window-account-refused")
elif step == "restarted":
    tab("Settings")
    find("jane-doe")
    tab("Events")
    find("Launch aborts at T-1")
    picture("window-after-restart")
elif step == "connect":
    tab("Settings")
    for _ in range(2):
        press("Connect", BUTTON)
        time.sleep(8)
    picture("window-agents")
print("ok:", step, flush=True)
