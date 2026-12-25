import os, subprocess, sys, time
from pathlib import Path

root = Path(sys.argv[1])
bash = r"C:\Program Files\Git\bin\bash.exe"
shells = {
    "bash": lambda c: [bash, "-c", c],
    "powershell": lambda c: ["powershell.exe", "-NoProfile", "-Command", c],
    "pwsh": lambda c: ["pwsh.exe", "-NoProfile", "-Command", c],
    "cmd": lambda c: 'cmd.exe /C "' + c + '"',
}
env = os.environ | {"PROBE_EXIT": "1"}
for subsystem in ("gui", "console"):
    for folder in ("plain", "with space"):
        exe = root / subsystem / folder / "gitika.exe"
        back, slash = str(exe), exe.as_posix()
        commands = {
            "slash": f"{slash} hook x",
            "back": f"{back} hook x",
            "cd": f"cd '{exe.parent.as_posix()}/'; ./gitika.exe hook x",
            "wrap": f"powershell -NoProfile -Command \"& '{slash}' hook x\"",
            "wrapcat": f"powershell -NoProfile -Command \"& '{slash}' hook x | Out-Default; exit $LASTEXITCODE\"",
            "quoted": f'"{back}" hook x',
        }
        for name, command in commands.items():
            for shell, build in shells.items():
                started = time.time()
                try:
                    done = subprocess.run(build(command), input=b'{"session_id":"s"}\n', capture_output=True, env=env, timeout=20)
                    out = done.stdout.decode("utf-8", "replace").strip()
                    result = f"exit={done.returncode} ran={'OUT' in out} utf8={'é' in out} stdin={'session_id' in out}"
                except subprocess.TimeoutExpired:
                    result = "timeout"
                print(f"{subsystem:8}{folder:11}{name:9}{shell:11}{result} {time.time() - started:.1f}s", flush=True)
