"""Generate a public synthetic monthly PDF through the same CLI used by the timer."""
import json
import os
import subprocess
import sys
import tempfile
from datetime import datetime, timedelta, timezone
from pathlib import Path


def main(binary, output):
    now = datetime.now(timezone.utc)
    last = now.date().replace(day=1) - timedelta(days=1)
    first = last.replace(day=1)
    with tempfile.TemporaryDirectory() as work:
        args = [binary, "security", "report", "--edition", "monthly", "--hour", "0",
                "--timezone", "UTC", "--language", "de"]
        for label in ("demo-web", "demo-worker"):
            history = []
            for index in range(last.day):
                if label == "demo-worker" and 10 <= index < 14:
                    continue
                day = first + timedelta(days=index)
                history.append({"checked_at": f"{day}T16:00:00Z", "critical": 0,
                                "warnings": int(label == "demo-web"), "unknown": 0})
            state = Path(work) / (label + ".json")
            report = {"checked_at": (now - timedelta(minutes=5)).isoformat(),
                      "release": {"status": "up_to_date"},
                      "host": {"status": "update_available" if label == "demo-web" else "up_to_date"},
                      "inventory": {"status": "checked"}}
            with open(os.open(state, os.O_CREAT | os.O_WRONLY, 0o600), "w") as stream:
                json.dump({"version": 1, "report": report, "history": history}, stream)
            args.extend(["--input", f"{label}={state}"])
        result = json.loads(subprocess.check_output([*args, "--format", "json"]))
        assert result["day_coverage"] == {"all_hosts": last.day - 4, "some_hosts": 4, "no_hosts": 0}
        assert result["longest_observation_gaps"]["demo-worker"]["days"] == 4
        with open(output, "wb") as stream:
            subprocess.run([*args, "--format", "pdf"], stdout=stream, check=True)


if __name__ == "__main__":
    main(*sys.argv[1:])
