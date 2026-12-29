"""Unit tests for portos_tricks: planning arithmetic and the correction loops, against a fake port."""

import io
import json
import math
import unittest

from portos_tricks import (
    Bounds, NotArrived, NotCarriedOut, HoldProblem, Port, Pose, Robot, RobotError, angle_diff, bearing, drive_plan,
    turn_plan, _error,
)


class Planning(unittest.TestCase):
    def test_turn_plan_scales_omega_over_whole_seconds(self):
        self.assertEqual(turn_plan(73), [(0.637, 2000)])
        self.assertEqual(turn_plan(90), [(0.7854, 2000)])
        self.assertEqual(turn_plan(180), [(0.7854, 4000)])
        self.assertEqual(turn_plan(-45), [(-0.7854, 1000)])
        self.assertEqual(turn_plan(0), [])

    def test_turn_plan_splits_a_turn_longer_than_one_move(self):
        plan = turn_plan(360)
        self.assertEqual(len(plan), 2)
        for omega, duration in plan:
            self.assertLessEqual(abs(omega), Bounds().max_omega)
            self.assertLessEqual(duration, Bounds().max_duration_ms)
        self.assertAlmostEqual(sum(o * d / 1000 for o, d in plan), 2 * math.pi, places=3)

    def test_drive_plan_stays_inside_the_bounds(self):
        self.assertEqual(drive_plan(1.0), (0.25, 4000))
        self.assertEqual(drive_plan(0.1), (0.1, 1000))
        self.assertEqual(drive_plan(-0.3), (-0.3, 1000))
        self.assertEqual(drive_plan(9.0), (0.3, 5000))

    def test_angle_diff_takes_the_short_way(self):
        self.assertEqual(angle_diff(10, 350), 20)
        self.assertEqual(angle_diff(350, 10), -20)
        self.assertEqual(angle_diff(180, 0), 180)
        self.assertEqual(bearing(0, 0, 0, 1), 90)
        self.assertEqual(bearing(0, 0, -1, 0), 180)


class FakePort:
    """A robot on an open floor: moves follow the kinematics, scaled by `turn_gain` for turns, with
    an optional wall at x = wall_x that stops forward motion."""

    def __init__(self, x=0.0, y=0.0, heading=0.0, turn_gain=1.0, wall_x=None):
        self.x, self.y, self.heading = x, y, heading
        self.turn_gain = turn_gain
        self.wall_x = wall_x
        self.env = {}
        self.calls = []
        self.trips = []
        self.trip_error = None
        self.trip_pose = True  # False: the arrival reply carries no pose

    def _pose(self):
        return {"point": {"type": "Point", "coordinates": [self.x, self.y]}, "heading": self.heading,
                "relativeToGroupRouteId": "map:0", "observedAt": "2026-11-11T00:00:00Z"}

    def json(self, args):
        self.calls.append(list(args))
        if args[:2] == ["session", "hold"]:
            return {"holdId": "h1", "lease": "secret", "pose": None}
        if args[:2] == ["endpoint", "attribute"]:
            return {"value": self._pose()}
        if args[:2] == ["message", "remote-control/move"]:
            body = json.loads(args[args.index("--body") + 1])
            seconds = body["duration"] / 1000.0
            turned = math.degrees(body["omega"] * seconds) * self.turn_gain
            self.heading = (self.heading + turned) % 360
            step = body["velocity"] * seconds
            nx = self.x + step * math.cos(math.radians(self.heading))
            if self.wall_x is not None and nx > self.wall_x:
                nx = self.wall_x
            self.y += (nx - self.x) * math.tan(math.radians(self.heading)) if abs(math.cos(math.radians(self.heading))) > 1e-9 else step
            self.x = nx
            return {"id": "req", "status": "SUCCEEDED", "results": [], "errors": []}  # accepted, nothing measured
        if args[:2] == ["message", "go-to-point"]:
            self.trips.append(list(args))
            if self.trip_error is not None:
                raise self.trip_error
            tx, ty = (float(v) for v in args[args.index("--") + 1:])
            self.x, self.y = tx, ty
            body = {"operationalState": "STOPPED"}
            if self.trip_pose:
                body["pose"] = self._pose()
            return {"results": [{"message": {"body": body}}]}
        if args[:2] == ["group", "list"]:
            pages = self.group_pages()
            return pages[1] if "--next-token" in args else pages[0]
        raise AssertionError("unexpected port call %s" % args)

    def group_pages(self):
        spatial = "port1/systems/zero/capability-interfaces/spatial"
        square = {"type": "MultiPolygon", "coordinates": [[[[0, 0], [2, 0], [2, 2], [0, 2], [0, 0]]]]}
        hall = {"id": "g/hall", "name": {"type": "PLAIN", "value": "Hall"}, "attributes": [
            {"namespace": spatial, "name": "geometry", "groupRouteId": "gr/old"},
            {"namespace": spatial, "name": "geometry", "groupRouteId": "gr/hall",
             "value": {"relativeToGroupRouteId": "map:0", "shape": square}}]}
        other_map = {"id": "g/upstairs", "name": {"type": "PLAIN", "value": "Upstairs"}, "attributes": [
            {"namespace": spatial, "name": "geometry", "value": {"relativeToGroupRouteId": "map:1", "shape": square}}]}
        speakers = {"id": "g/speakers", "name": {"type": "PLAIN", "value": "Speakers"}}
        return [{"groups": [hall, speakers], "next_token": "page2"}, {"groups": [other_map]}]

    def run(self, args):
        self.calls.append(list(args))
        return 0, "{}", ""


class DockedPort(FakePort):
    """A held robot still on its dock: until a move arrives it reports no pose."""

    def json(self, args):
        moved = any(call[:2] == ["message", "remote-control/move"] for call in self.calls)
        if args[:2] == ["endpoint", "attribute"] and not moved:
            self.calls.append(list(args))
            raise RobotError(1, "attribute spatial/pose could not be read")
        return super().json(args)


class Starting(unittest.TestCase):
    def test_start_drives_a_docked_robot_off_before_reading_its_pose(self):
        port = DockedPort()
        pose = Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None).start()
        self.assertEqual(pose.heading, 0)
        moves = [call for call in port.calls if call[:2] == ["message", "remote-control/move"]]
        self.assertEqual(len(moves), 1)
        self.assertEqual(json.loads(moves[0][-1]), {"velocity": 0, "omega": 0, "duration": 1000})

    def test_start_sends_nothing_to_a_robot_that_reports_its_heading(self):
        port = FakePort()
        Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None).start()
        self.assertEqual([call[:2] for call in port.calls], [["endpoint", "attribute"]])


class UnreadablePort(Port):
    """The real Port in front of a robot that has never reported a pose: every read fails the way
    `port --json` prints it, and moves are accepted."""

    def run(self, args):
        if args[:2] != ["endpoint", "attribute"]:
            return 0, "{}", ""
        message = "attribute spatial/pose could not be read: the provider answered but reported no value"
        return 1, "", json.dumps({"error": {"message": message, "type": "cli_error"}}, indent=2) + "\n"


class NoPose(unittest.TestCase):
    def robot(self, port):
        return Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None)

    def test_reads_and_start_say_the_robot_has_not_reported_a_pose(self):
        for name in ("pose", "where", "start"):
            with self.subTest(name), self.assertRaises(RobotError) as failed:
                getattr(self.robot(UnreadablePort()), name)()
            self.assertIn("has not reported a pose", failed.exception.detail)
            self.assertIn("reported no value", failed.exception.detail)

    def test_a_reply_without_a_position_says_so_too(self):
        port = FakePort()
        port.json = lambda args: {"value": None}
        with self.assertRaises(RobotError) as failed:
            self.robot(port).pose()
        self.assertIn("has not reported a pose", failed.exception.detail)


class CliErrors(unittest.TestCase):
    def test_an_indented_json_error_on_stderr_gives_its_message_and_code(self):
        body = json.dumps({"error": {"message": "device is offline", "type": "api_error",
                                     "code": "DEVICE_OFFLINE", "status": 409}}, indent=2)
        cases = {
            "alone": ("", body, "device is offline (DEVICE_OFFLINE)"),
            "after a log line": ("", "warning: retrying\n" + body + "\n", "device is offline (DEVICE_OFFLINE)"),
            "beside a reply without a message": ('{"accepted": 0}', body, "device is offline (DEVICE_OFFLINE)"),
            "not JSON": ("", "starting\nport: no such endpoint\n", "port: no such endpoint"),
        }
        for name, (out, err, want) in cases.items():
            with self.subTest(name):
                self.assertEqual(_error(1, out, err).detail, want)


class Correction(unittest.TestCase):
    def robot(self, port):
        return Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None)

    def test_turn_by_corrects_a_short_turn(self):
        port = FakePort(turn_gain=0.9)  # every turn delivers 90 percent
        robot = self.robot(port)
        robot.pose()
        turned = robot.turn_by(90)
        self.assertLess(abs(turned - 90), 5)
        moves = [c for c in port.calls if c[:2] == ["message", "remote-control/move"]]
        self.assertEqual(len(moves), 2, "one turn, then one correction for the missing 9 degrees")

    def test_turn_to_turns_the_short_way(self):
        port = FakePort(heading=350)
        robot = self.robot(port)
        robot.pose()
        robot.turn_to(20)
        last = [c for c in port.calls if c[:2] == ["message", "remote-control/move"]][-1]
        body = json.loads(last[last.index("--body") + 1])
        self.assertGreater(body["omega"], 0, "350 to 20 is a 30 degree left turn")
        self.assertLess(abs(angle_diff(20, port.heading)), 5)

    def test_drive_to_reaches_the_point_in_legs_of_a_metre(self):
        port = FakePort()
        robot = self.robot(port)
        robot.pose()
        pose = robot.drive_to(2.5, 0.0)
        self.assertLess(math.hypot(pose.x - 2.5, pose.y), 0.10)
        legs = [json.loads(c[c.index("--body") + 1]) for c in port.calls if c[:2] == ["message", "remote-control/move"]]
        for leg in legs:
            self.assertLessEqual(abs(leg["velocity"] * leg["duration"] / 1000), 1.0 + 1e-9)
        self.assertEqual(len(robot.trail), 1 + len(legs))

    def test_drive_to_aims_before_driving(self):
        port = FakePort(heading=0)
        robot = self.robot(port)
        robot.pose()
        robot.drive_to(0.0, 1.0)
        first = json.loads(port.calls[1][port.calls[1].index("--body") + 1])
        self.assertEqual(first["velocity"], 0.0, "the first move turns toward the point")
        self.assertGreater(first["omega"], 0)

    def test_drive_to_reports_where_a_stall_stopped_it(self):
        port = FakePort(wall_x=0.5)
        robot = self.robot(port)
        robot.pose()
        with self.assertRaises(NotCarriedOut) as stalled:
            robot.drive_to(2.0, 0.0)
        self.assertAlmostEqual(stalled.exception.pose.x, 0.5)

    def test_drive_to_drives_on_when_the_aim_misses_by_less_than_the_tolerance(self):
        port = FakePort(heading=0)
        robot = self.robot(port)
        robot.pose()
        pose = robot.drive_to(0.4, 0.04)  # 5.7 degrees off, a 4 cm miss
        first = json.loads(port.calls[1][port.calls[1].index("--body") + 1])
        self.assertGreater(first["velocity"], 0, "no correction turn for a miss inside the tolerance")
        self.assertLess(math.hypot(pose.x - 0.4, pose.y - 0.04), 0.10)

    def test_a_small_correction_the_robot_refuses_is_close_enough(self):
        port = FakePort(heading=0, turn_gain=0.8)  # 6 degrees asked, 4.8 delivered: under the 5 degree floor
        robot = self.robot(port)
        robot.pose()
        pose = robot.turn_to(6)
        self.assertLess(abs(angle_diff(6, pose.heading)), 2)

    def test_a_large_turn_the_robot_refuses_still_raises(self):
        port = FakePort(heading=0, turn_gain=0.04)
        robot = self.robot(port)
        robot.pose()
        with self.assertRaises(NotCarriedOut):
            robot.turn_to(90)

    def test_move_waits_out_its_duration_then_reads_the_pose(self):
        port = FakePort()
        waits = []
        robot = Robot("vacuum", port=port, log=io.StringIO(), sleep=waits.append, clock=lambda: 10.0)
        robot.pose()
        reply = robot.forward(0.5)
        self.assertEqual(waits, [2.0 + 0.5], "the move's 2000 ms plus the settle")
        self.assertEqual(port.calls[-1][:2], ["endpoint", "attribute"], "the pose is read after the wait")
        self.assertAlmostEqual(reply.distance, 0.5)
        self.assertAlmostEqual(reply.pose.x, 0.5)

    def test_a_left_turn_past_180_measures_as_left(self):
        port = FakePort(heading=0)
        robot = self.robot(port)
        robot.pose()
        reply = robot.move(0.0, 0.8, 5000)
        self.assertAlmostEqual(reply.turned, math.degrees(4.0), places=3)

    def test_drive_to_gives_up_after_its_moves(self):
        port = FakePort()
        robot = self.robot(port)
        robot.pose()
        with self.assertRaises(NotArrived):
            robot.drive_to(5.0, 0.0, max_moves=2)


class GoingTo(unittest.TestCase):
    def robot(self, port):
        return Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None)

    def test_go_to_returns_the_arrival_pose_and_remembers_it(self):
        port = FakePort()
        robot = self.robot(port)
        pose = robot.go_to(1.5, -2.0)
        self.assertEqual((pose.x, pose.y), (1.5, -2.0))
        self.assertEqual(robot.where(), pose)
        self.assertEqual(robot.trail[-1], (1.5, -2.0))

    def test_go_to_returns_none_when_the_reply_has_no_pose(self):
        port = FakePort()
        port.trip_pose = False
        robot = self.robot(port)
        self.assertIsNone(robot.go_to(1.5, -2.0))
        self.assertEqual(port.calls[-1][:2], ["message", "go-to-point"], "no pose read follows")
        self.assertIsNone(robot.last_pose)

    def test_go_to_passes_negative_numbers_after_a_terminator(self):
        port = FakePort()
        self.robot(port).go_to(-2, 3.25, frame="sim/floor")
        self.assertEqual(port.trips[0], ["message", "go-to-point", "vacuum", "--frame", "sim/floor", "--", "-2.0", "3.25"])

    def test_go_to_leaves_the_frame_to_the_host_by_default(self):
        port = FakePort()
        self.robot(port).go_to(1, 1)
        self.assertNotIn("--frame", port.trips[0])

    def test_go_to_takes_the_frame_of_the_newest_pose_it_has_seen(self):
        port = FakePort()
        robot = self.robot(port)
        robot.pose()
        robot.go_to(1, 1)
        at = port.trips[0].index("--frame")
        self.assertEqual(port.trips[0][at + 1], robot.where().frame)
        self.assertTrue(robot.where().frame)

    def test_a_failed_trip_raises_with_the_pose_where_the_robot_is(self):
        port = FakePort(x=0.5, y=0.5)
        port.trip_error = NotCarriedOut(10, "the robot was still travelling after 3m0s; it was told to stop")
        robot = self.robot(port)
        with self.assertRaises(NotCarriedOut) as failed:
            robot.go_to(4, 4)
        self.assertEqual((failed.exception.pose.x, failed.exception.pose.y), (0.5, 0.5))

    def test_a_refusal_is_a_plain_error_with_its_reason(self):
        port = FakePort()
        port.trip_error = RobotError(1, "the point (40.00, 0.00) is outside the map")
        with self.assertRaises(RobotError) as refused:
            self.robot(port).go_to(40, 0)
        self.assertIn("outside the map", refused.exception.detail)

    def test_json_goes_before_a_terminator(self):
        recorded = []

        class Capture(Port):
            def run(self, args):
                recorded.append(list(args))
                return 0, "{}", ""

        Capture().json(["message", "go-to-point", "vacuum", "--", "-1.0", "2.0"])
        self.assertEqual(recorded[0], ["message", "go-to-point", "vacuum", "--json", "--", "-1.0", "2.0"])
        Capture().json(["session", "release", "h1"])
        self.assertEqual(recorded[1], ["session", "release", "h1", "--json"])


class Holding(unittest.TestCase):
    def test_with_block_releases_the_hold_it_opened_even_on_failure(self):
        port = FakePort()
        with self.assertRaises(RuntimeError):
            with Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None):
                self.assertEqual(port.env["PORTOS_LEASE"], "secret")
                raise RuntimeError("trick failed")
        self.assertIn(["session", "release", "h1", "--json"], port.calls)
        self.assertNotIn("PORTOS_LEASE", port.env)

    def test_camera_true_holds_the_camera_too(self):
        port = FakePort()
        with Robot("vacuum", port=port, camera=True, log=io.StringIO(), sleep=lambda _: None):
            pass
        hold = next(c for c in port.calls if c[:2] == ["session", "hold"])
        self.assertIn("--camera", hold)
        self.assertIn("--motion", hold)

    def test_an_existing_lease_is_used_and_left_open(self):
        port = FakePort()
        port.env["PORTOS_LEASE"] = "theirs"
        with Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None):
            pass
        self.assertFalse([c for c in port.calls if c[:1] == ["session"]], "no hold opened or released")
        self.assertEqual(port.env["PORTOS_LEASE"], "theirs")

    def test_checkpoint_prints_one_json_line_with_the_pose(self):
        port = FakePort(x=1.0, y=2.0, heading=90)
        robot = Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None)
        robot.pose()
        out = io.StringIO()
        import contextlib
        with contextlib.redirect_stdout(out):
            robot.checkpoint("arrived", frames=["a.jpg"])
        record = json.loads(out.getvalue())
        self.assertEqual(record["checkpoint"], "arrived")
        self.assertEqual(record["frames"], ["a.jpg"])
        self.assertEqual(record["pose"]["x"], 1.0)

    def test_errors_map_from_exit_codes(self):
        failure = _error(13, json.dumps({"error": {"message": "hold_lease_required: no lease"}}), "")
        self.assertIsInstance(failure, HoldProblem)
        self.assertEqual(failure.detail, "hold_lease_required: no lease")


class Mapping(unittest.TestCase):
    def test_rooms_are_the_groups_in_the_pose_frame_across_pages(self):
        port = FakePort()
        robot = Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None)
        rooms = robot.rooms()
        self.assertEqual([room["name"] for room in rooms], ["Hall"])
        self.assertEqual(rooms[0]["shape"]["type"], "MultiPolygon")
        listed = [c for c in port.calls if c[:2] == ["group", "list"]]
        self.assertEqual(len(listed), 2, "follows next_token to the second page")
        self.assertIn("interfaces.attributes", listed[0])
        self.assertEqual([room["name"] for room in robot.rooms("map:1")], ["Upstairs"])

    def test_scene_renders(self):
        from render_map import render, ROBOT
        port = FakePort(x=1.0, y=1.0, heading=0)
        robot = Robot("vacuum", port=port, log=io.StringIO(), sleep=lambda _: None)
        robot.pose()
        scene = robot.scene(places=[{"name": "Dock", "x": 0.5, "y": 0.5}])
        self.assertEqual(scene["robot"], {"x": 1.0, "y": 1.0, "heading": 0})
        self.assertEqual(scene["trail"], [[1.0, 1.0]])
        canvas = render(json.loads(json.dumps(scene)), scale=10, margin=0)
        self.assertEqual(canvas.pixels[3 * (10 * canvas.width + 10):3 * (10 * canvas.width + 10) + 3], bytearray(ROBOT))


class Rendering(unittest.TestCase):
    def test_render_draws_rooms_holes_and_the_robot(self):
        from render_map import render, ROBOT, WHITE
        scene = {"rooms": [{"name": "Hall", "shape": {"type": "Polygon", "coordinates": [
            [[0, 0], [4, 0], [4, 4], [0, 4], [0, 0]], [[1, 1], [3, 1], [3, 3], [1, 3], [1, 1]]]}}],
            "robot": {"x": 0.5, "y": 0.5, "heading": 0}}
        canvas = render(scene, scale=10, margin=0)

        def colour(x, y):
            i = 3 * (int((4 - y) * 10) * canvas.width + int(x * 10))
            return tuple(canvas.pixels[i:i + 3])
        self.assertEqual((canvas.width, canvas.height), (41, 41))
        self.assertEqual(colour(0.5, 0.5), ROBOT)
        self.assertEqual(colour(1.55, 2.35), WHITE, "the hole is not filled")
        self.assertNotIn(colour(0.5, 3.5), (WHITE, ROBOT), "the room is filled")
        self.assertEqual(canvas.png()[:4], bytes([0x89]) + b"PNG")


if __name__ == "__main__":
    unittest.main()
