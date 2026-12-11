"""Patrol: check left, the middle and right, saving a frame at each.

    python3 tricks/patrol/run.py <camera> --out patrol/ [--tilt 60] [--spread 90]
    python3 tricks/patrol/run.py <camera> --out patrol/ --every 120 --for 3600

Checks spread degrees either side of the middle of the pan range, then turns back to the middle.
Prints one checkpoint line, {"checkpoint": "patrol", "frames": [{name, path, pan, tilt}], ...},
for you to look at each frame. With --every it patrols again every that many seconds for --for
seconds, each round in out/round-001 and so on, with one "patrol-round" checkpoint per round: an
idle watch that keeps a shared hold busy for up to its hour. The hold is released only if this script opened it (PORTOS_LEASE
unset).
"""

import argparse
import json
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))

from portos_camera import PATROL_SPREAD, Camera, CameraError, Port  # noqa: E402


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("camera")
    parser.add_argument("--tilt", type=float, default=None, help="tilt up from the bottom end to patrol at")
    parser.add_argument("--spread", type=float, default=PATROL_SPREAD,
                        help="degrees either side of the middle to check")
    parser.add_argument("--out", default="patrol", help="directory for the frames")
    parser.add_argument("--every", type=float, default=0, help="patrol again every this many seconds")
    parser.add_argument("--for", dest="duration", type=float, default=0,
                        help="with --every, how many seconds to keep patrolling")
    parser.add_argument("--cli", default="port", help="the port binary")
    parser.add_argument("--config-dir", default="", help="passed to port as --config-dir")
    args = parser.parse_args(argv)
    if (args.every > 0) != (args.duration > 0):
        parser.error("--every and --for go together")

    try:
        with Camera(args.camera, Port(args.cli, args.config_dir)) as camera:
            if args.every > 0:
                rounds = camera.patrol_rounds(args.out, args.every, args.duration, args.tilt, args.spread)
                camera.checkpoint("patrol", rounds=len(rounds), retried=sum(r["tries"] > 1 for r in rounds))
            else:
                frames = camera.patrol(args.out, args.tilt, args.spread)
                camera.checkpoint("patrol", frames=frames)
    except CameraError as failure:
        print(json.dumps({"trick": "patrol", "ok": False, "error": str(failure)}), flush=True)
        return 1
    print(json.dumps({"trick": "patrol", "ok": True}), flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
