import importlib.util
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from beehive_plugin import AutoCompactionContext, Compact, ModelInfo, SessionInfo

PLUGINS = Path(__file__).resolve().parents[2] / "plugins"


def load(name: str):
    spec = importlib.util.spec_from_file_location(f"default_{name}", PLUGINS / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class ToolOutputReminder(unittest.TestCase):
    def test_fires_at_the_percent_of_the_lower_of_window_and_token_limit(self):
        reminder = load("tool_output_reminder")
        self.assertEqual(reminder.PERCENT, 20)
        self.assertFalse(reminder.at_or_above(19, 100, 20))
        self.assertTrue(reminder.at_or_above(20, 100, 20))
        self.assertFalse(reminder.at_or_above(20, 100, 0))
        self.assertFalse(reminder.at_or_above(20, 100, None))
        self.assertEqual(reminder.window_tokens(1_000_000, None), 1_000_000)
        self.assertEqual(reminder.window_tokens(1_000_000, 200_000), 200_000)
        self.assertEqual(reminder.window_tokens(100_000, 200_000), 100_000)
        self.assertTrue(reminder.at_or_above(40_000, reminder.window_tokens(1_000_000, 200_000), 20))


class AutoCompaction(unittest.TestCase):
    def test_default_thresholds(self):
        threshold = load("auto_compaction").threshold
        for window, output, expected in [
            (1_048_576, 32_000, 996_147),
            (131_072, 32_768, 81_920),
            (128_000, 0, 111_616),
            (0, 0, 0),
        ]:
            with self.subTest(window=window):
                self.assertEqual(threshold(window, output, 16_384, 20_000), expected)

    def test_limits(self):
        threshold = load("auto_compaction").threshold
        # the lower of percent and token limit; retention floor; headroom floor; impossible output
        self.assertEqual(threshold(1_000_000, 10_000, 1_000, 1_000, percent=90, token_limit=None), 900_000)
        self.assertEqual(threshold(1_000_000, 10_000, 1_000, 1_000, percent=90, token_limit=200_000), 200_000)
        self.assertEqual(threshold(100_000, 10_000, 1_000, 1_000, percent=90, token_limit=200_000), 85_904)
        self.assertEqual(threshold(131_072, 32_768, 1, 10, percent=95), 94_208)
        self.assertEqual(threshold(128_000, 16_384, 16_384, 20_000, percent=1), 52_769)
        self.assertEqual(threshold(65_536, 32_000, 16_384, 20_000, percent=1), 17_152)
        self.assertEqual(threshold(128_000, 124_000, 16_384, 20_000), 0)

    def test_hook_fires_strictly_above_the_threshold(self):
        plugin = load("auto_compaction")
        session = SessionInfo("a", "s", "/", None, 0, False)
        model = ModelInfo("p", "m", 1_048_576, 32_000)

        def ask(tokens, enabled=True):
            plugin.ENABLED = enabled
            return plugin.compact(AutoCompactionContext(session, model, tokens, 1_048_576, 32_000, 16_384, 20_000))

        self.assertIsNone(ask(996_147))
        self.assertEqual(ask(996_148), Compact())
        self.assertIsNone(ask(996_148, enabled=False))


class ProviderRejection(unittest.TestCase):
    def test_delivery_modes(self):
        plugin = load("provider_rejection")
        for delivery, hide_reply, hide_prompt, report_to in [
            ("show", False, False, None),
            ("silence", True, True, None),
            ("route", False, True, "hr"),
        ]:
            with self.subTest(delivery=delivery):
                actions = plugin.actions(delivery, " hr ")
                self.assertEqual(
                    (actions.hide_reply, actions.hide_prompt, actions.prompt, actions.report_to),
                    (hide_reply, hide_prompt, plugin.RECOVERY_PROMPT, report_to),
                )


class RemovedDecorators(unittest.TestCase):
    def test_fail_loudly_naming_the_file_and_the_replacement(self):
        with tempfile.TemporaryDirectory() as tmp:
            old = Path(tmp) / "tool_output_reminder.py"
            old.write_text(
                "from beehive_plugin import tool_output_reminder\n@tool_output_reminder\ndef r(ctx):\n    return 40\n"
            )
            code = f"exec(compile(open({str(old)!r}).read(), {str(old)!r}, 'exec'))"
            out = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True)
        self.assertNotEqual(out.returncode, 0)
        self.assertIn(f"{old}: @tool_output_reminder was removed; write an @on_model_request hook", out.stderr)


if __name__ == "__main__":
    unittest.main()
