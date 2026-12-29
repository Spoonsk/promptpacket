import unittest

from _support import PYTHON_DIR  # noqa: F401  (sets sys.path)

from promptpacket.errors import WrapperError
from promptpacket.forward import forward


class FakeChild:
    def __init__(self, returncode=0, send_error=None):
        self.returncode = returncode
        self.sent_signals = []
        self.send_error = send_error
        self.wait_called = False

    def send_signal(self, signum):
        if self.send_error is not None:
            raise self.send_error
        self.sent_signals.append(signum)

    def wait(self):
        self.wait_called = True
        return self.returncode


class FakeSignalModule:
    SIGINT = 2
    SIGTERM = 15
    SIGHUP = 1
    SIGQUIT = 3

    def __init__(self, children_by_signal=None):
        self.handlers = {}
        self.installed = {}
        self.registered = []
        self.previous = {
            self.SIGINT: "prev-int",
            self.SIGTERM: "prev-term",
            self.SIGHUP: "prev-hup",
            self.SIGQUIT: "prev-quit",
        }
        self.children_by_signal = children_by_signal or {}

    def getsignal(self, signum):
        return self.previous.get(signum)

    def signal(self, signum, handler):
        self.handlers[signum] = handler
        if callable(handler):
            self.installed[signum] = handler
            self.registered.append((signum, handler))


class ForwardTests(unittest.TestCase):
    def test_forward_forwards_args_and_exit_code(self):
        calls = []
        child = FakeChild(returncode=7)

        def popen(args):
            calls.append(args)
            return child

        signals = FakeSignalModule()
        code = forward(
            "/cache/promptpacket",
            ["args", "one", "--flag", "two words", ""],
            popen_impl=popen,
            signal_module=signals,
            platform_name="linux",
        )
        self.assertEqual(code, 7)
        self.assertEqual(calls, [["/cache/promptpacket", "args", "one", "--flag", "two words", ""]])
        self.assertTrue(child.wait_called)
        self.assertEqual(
            [signum for signum, _ in signals.registered],
            [signals.SIGINT, signals.SIGTERM, signals.SIGHUP, signals.SIGQUIT],
        )

    def test_forward_forwards_signals_to_child_and_restores_handlers(self):
        child = FakeChild(returncode=0)
        signals = FakeSignalModule()
        forward(
            "/cache/promptpacket",
            [],
            popen_impl=lambda args: child,
            signal_module=signals,
            platform_name="linux",
        )
        for signum in (signals.SIGINT, signals.SIGTERM, signals.SIGHUP):
            signals.installed[signum](signum, None)
        self.assertEqual(child.sent_signals, [2, 15, 1])
        # Handlers are restored after the child exits.
        self.assertEqual(signals.handlers[signals.SIGINT], "prev-int")
        self.assertEqual(signals.handlers[signals.SIGQUIT], "prev-quit")

    def test_forward_windows_only_installs_two_signal_handlers(self):
        child = FakeChild(returncode=0)
        signals = FakeSignalModule()
        forward(
            "/cache/promptpacket.exe",
            ["--version"],
            popen_impl=lambda args: child,
            signal_module=signals,
            platform_name="win32",
        )
        self.assertEqual(
            [signum for signum, _ in signals.registered],
            [signals.SIGINT, signals.SIGTERM],
        )

    def test_forward_signal_send_failure_is_ignored(self):
        child = FakeChild(returncode=0, send_error=OSError("gone"))
        signals = FakeSignalModule()
        forward(
            "/cache/promptpacket",
            [],
            popen_impl=lambda args: child,
            signal_module=signals,
            platform_name="linux",
        )
        signals.installed[signals.SIGINT](signals.SIGINT, None)
        self.assertEqual(child.sent_signals, [])

    def test_forward_maps_negative_returncode_to_signal_exit_code(self):
        for code, expected in [(-2, 130), (-15, 143), (-9, 137)]:
            with self.subTest(code=code):
                child = FakeChild(returncode=code)
                signals = FakeSignalModule()
                self.assertEqual(
                    forward(
                        "/cache/promptpacket",
                        [],
                        popen_impl=lambda args, c=child: c,
                        signal_module=signals,
                        platform_name="linux",
                    ),
                    expected,
                )

    def test_forward_non_int_returncode_and_start_failure(self):
        child = FakeChild(returncode=None)
        signals = FakeSignalModule()
        self.assertEqual(
            forward(
                "/cache/promptpacket",
                [],
                popen_impl=lambda args: child,
                signal_module=signals,
                platform_name="linux",
            ),
            1,
        )

        def failing(args):
            raise OSError("cannot exec")

        with self.assertRaisesRegex(WrapperError, "failed to start"):
            forward(
                "/cache/promptpacket",
                [],
                popen_impl=failing,
                signal_module=FakeSignalModule(),
                platform_name="linux",
            )
        with self.assertRaisesRegex(WrapperError, "failed to start"):
            forward(
                "/cache/promptpacket",
                [],
                popen_impl=lambda args: None,
                signal_module=FakeSignalModule(),
                platform_name="linux",
            )


if __name__ == "__main__":
    unittest.main()
