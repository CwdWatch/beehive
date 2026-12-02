"""Plugin host: ``python -m beehive_plugin.host list|serve --dir DIR ...``.

``list`` prints the router models of every plugin file as one JSON document.
``serve`` speaks JSON lines on stdio: ``list_models`` and ``route`` requests from
Beehive; during ``route`` the host may send a ``usage`` request back and waits for
its response. Plugin files are re-imported whenever one changes on disk.
"""

from __future__ import annotations

import argparse
import json
import sys
import traceback
import types
from pathlib import Path

from . import (
    _POLICIES,
    _REGISTRY,
    ModelInfo,
    PlanUsage,
    PolicyContext,
    RouteContext,
    RouterModel,
    SessionInfo,
    TurnInfo,
)


class PluginError(Exception):
    def __init__(self, plugin: str, message: str):
        super().__init__(message)
        self.plugin = plugin
        self.message = message


def last_line(exc: BaseException) -> str:
    return traceback.format_exception_only(type(exc), exc)[-1].strip()


class Plugins:
    def __init__(self, dirs: list[Path]):
        self.dirs = dirs
        self.fingerprint: tuple | None = None
        self.models: dict[str, tuple[str, RouterModel]] = {}
        self.policies: dict[str, tuple[str, object]] = {}
        self.errors: list[dict] = []

    def files(self) -> list[Path]:
        found: list[Path] = []
        for directory in self.dirs:
            if directory.is_dir():
                found.extend(sorted(p for p in directory.glob("*.py") if p.is_file()))
        return found

    def reload_if_changed(self) -> None:
        files = self.files()
        fingerprint = tuple((str(p), p.stat().st_mtime_ns, p.stat().st_size) for p in files)
        if fingerprint == self.fingerprint:
            return
        self.fingerprint = fingerprint
        self.models, self.policies, self.errors = {}, {}, []
        for path in files:
            _REGISTRY.clear()
            _POLICIES.clear()
            try:
                # Compiled from source each time: a cached .pyc keyed by whole-second mtime
                # would serve a stale plugin after a same-size edit.
                module = types.ModuleType(f"beehive_plugin_user_{path.stem}")
                module.__file__ = str(path)
                exec(compile(path.read_text(), str(path), "exec"), module.__dict__)
            except BaseException as exc:  # a broken plugin must not hide the others
                self.errors.append({"plugin": str(path), "message": last_line(exc)})
                continue
            for model in _REGISTRY:
                self.models[model.id] = (str(path), model)
            for kind, function in _POLICIES.items():
                self.policies[kind] = (str(path), function)

    def policy(self, params: dict) -> dict:
        """Evaluate the compaction policy and tool-output reminder for one session/model."""
        self.reload_if_changed()
        ctx = PolicyContext(session=SessionInfo(**params["session"]), model=ModelInfo(**params["model"]))
        result: dict = {
            "compaction": None,
            "toolOutputReminderPercent": None,
            "providerRejection": None,
            "errors": list(self.errors),
        }
        for kind, key in (
            ("compaction", "compaction"),
            ("tool_output_reminder", "toolOutputReminderPercent"),
            ("provider_rejection", "providerRejection"),
        ):
            entry = self.policies.get(kind)
            if entry is None:
                continue
            plugin, function = entry
            try:
                value = function(ctx)
                if kind == "compaction":
                    value = {
                        "enabled": bool(value.enabled),
                        "thresholdPercent": float(value.threshold_percent),
                        "thresholdTokens": None if value.threshold_tokens is None else int(value.threshold_tokens),
                    }
                elif kind == "provider_rejection":
                    value = {"delivery": str(value.delivery), "targetSession": value.target_session}
                else:
                    value = 0 if value is None else int(value)
                result[key] = value
            except BaseException as exc:
                result["errors"].append({"plugin": plugin, "message": f"{function.__name__}: {last_line(exc)}"})
        return result

    def list_models(self) -> dict:
        self.reload_if_changed()
        return {
            "models": [
                {
                    "id": model.id,
                    "name": model.name,
                    "contextWindow": model.context_window,
                    "maxTokens": model.max_tokens,
                    "reasoning": model.reasoning,
                    "input": list(model.input),
                    "plugin": plugin,
                }
                for plugin, model in self.models.values()
            ],
            "errors": self.errors,
        }


# The protocol owns the real stdout; plugin prints go to stderr.
_PROTOCOL_OUT = sys.stdout
sys.stdout = sys.stderr


def send(message: dict) -> None:
    _PROTOCOL_OUT.write(json.dumps(message) + "\n")
    _PROTOCOL_OUT.flush()


_next_usage_id = 0


def usage_through_beehive(provider: str) -> PlanUsage | None:
    global _next_usage_id
    _next_usage_id += 1
    request_id = f"usage-{_next_usage_id}"
    send({"id": request_id, "method": "usage", "params": {"provider": provider}})
    while True:
        line = sys.stdin.readline()
        if not line:
            raise EOFError("Beehive closed the plugin host while a usage request was pending")
        reply = json.loads(line)
        if reply.get("id") != request_id:
            continue
        if "error" in reply:
            raise RuntimeError(reply["error"])
        value = reply.get("result")
        return PlanUsage(**value) if value else None


def route(plugins: Plugins, params: dict) -> str:
    plugins.reload_if_changed()
    entry = plugins.models.get(params["model"])
    if entry is None:
        raise PluginError("", f"router model {params['model']!r} is not defined by any plugin")
    plugin, model = entry
    session, turn = params["session"], params["turn"]
    ctx = RouteContext(
        session=SessionInfo(**session),
        turn=TurnInfo(**turn),
        available=list(params["available"]),
        _usage=usage_through_beehive,
    )
    try:
        target = model.route(ctx)
    except BaseException as exc:
        raise PluginError(plugin, last_line(exc)) from exc
    if not isinstance(target, str) or "/" not in target:
        raise PluginError(plugin, f"route() must return 'provider/model-id', got {target!r}")
    return target


def serve(plugins: Plugins) -> None:
    for line in sys.stdin:
        if not line.strip():
            continue
        request = json.loads(line)
        reply: dict = {"id": request["id"]}
        try:
            if request["method"] == "list_models":
                reply["result"] = plugins.list_models()
            elif request["method"] == "route":
                reply["result"] = {"model": route(plugins, request["params"])}
            else:
                reply["error"] = {"plugin": "", "message": f"unknown method {request['method']!r}"}
        except PluginError as exc:
            reply["error"] = {"plugin": exc.plugin, "message": exc.message}
        except BaseException as exc:
            reply["error"] = {"plugin": "", "message": last_line(exc)}
        send(reply)


def main() -> None:
    parser = argparse.ArgumentParser(prog="beehive_plugin.host")
    parser.add_argument("command", choices=["list", "serve", "policy"])
    parser.add_argument("--request", help="JSON request for `policy`")
    parser.add_argument("--dir", action="append", default=[], help="plugin directory (repeatable; later wins)")
    args = parser.parse_args()
    plugins = Plugins([Path(d) for d in args.dir])
    if args.command == "list":
        send(plugins.list_models())
    elif args.command == "policy":
        send(plugins.policy(json.loads(args.request)))
    else:
        serve(plugins)


if __name__ == "__main__":
    main()
