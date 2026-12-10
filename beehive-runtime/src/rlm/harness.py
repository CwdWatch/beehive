"""Persistent harness-state helpers for Beehive's RLM kernel.

The state model is intentionally small: it records prompt notes, memory,
skills, subagent specs, and refinement events in the session-local harness
store by default; pass ``group_=True`` for the store shared by every session in the
session's group, or ``global_=True`` for the cross-session global store.
Execution belongs to the Beehive host and the existing
``rlm.spawn`` recursion bridge.
"""

from __future__ import annotations

import contextlib
import copy
import json
import math
import re
import unicodedata
from collections.abc import Iterator
from dataclasses import asdict, dataclass, field, fields
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Literal
from uuid import uuid4

from .factory import require_factory_enabled, validate_factory_spec
from .paths import agent_dir as _agent_dir
from .paths import env_dir as _env_dir

HarnessKind = Literal["prompt", "memory", "skill", "subagent", "factory"]
HarnessScope = Literal["local", "group", "global"]

_DEFAULT_FILE_NAME = "harness_state.json"
_DEFAULT_HARNESS_DIR_NAME = "harness"
_KINDS: tuple[HarnessKind, ...] = ("prompt", "memory", "skill", "subagent", "factory")
_state_cache: dict[tuple[Path, Path, HarnessScope], "HarnessState"] = {}


def _now() -> str:
    return datetime.now(timezone.utc).isoformat()


def _slug(raw: str, fallback: str) -> str:
    normalized = "".join(ch.lower() if ch.isalnum() else "_" for ch in raw.strip())
    normalized = "_".join(part for part in normalized.split("_") if part)
    return (normalized or fallback)[:80]


_CJK_TERM_CHARS = re.compile(
    r"[\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff\uac00-\ud7af"
    r"\U00020000-\U0002a6df\U0002a700-\U0002b73f\U0002b740-\U0002b81f"
    r"\U0002b820-\U0002ceaf\U0002ceb0-\U0002ebef\U0002ebf0-\U0002ee5f"
    r"\U0002f800-\U0002fa1f\U00030000-\U0003134f\U00031350-\U000323af"
    r"\U000323b0-\U0003347f]"
)


def _harness_query_runs(text: str) -> list[str]:
    """Split lowercase text into word runs.

    Letters, digits, and combining marks of any script share a run;
    punctuation and symbols end it. Runs break only at CJK boundaries:
    accented Latin stays whole (naïve) while spacing-free CJK is cut
    apart from adjacent words it would otherwise swallow (修复login).
    """
    runs: list[str] = []
    run: list[str] = []
    run_is_cjk = False
    for ch in text:
        if unicodedata.category(ch).startswith("M") or ch.isalnum():
            ch_is_cjk = bool(_CJK_TERM_CHARS.match(ch))
            if run and ch_is_cjk != run_is_cjk:
                runs.append("".join(run))
                run = []
            run_is_cjk = ch_is_cjk
            run.append(ch)
        elif run:
            runs.append("".join(run))
            run = []
    if run:
        runs.append("".join(run))
    return runs


def _harness_query_terms(query: str) -> list[str]:
    """Tokenize a search query into lowercase substring terms.

    Letters and digits of every script form terms; punctuation and symbols
    only separate them, so ``worktree?`` never ranks entries by question
    marks. CJK runs carry no spaces between words, so each run becomes
    overlapping bigrams: ``修复登录`` yields ``修复``/``复登``/``登录`` and
    still matches an entry containing ``登录故障``. Each term counts once.
    Minimum lengths stay below the digest builder's four-character cut
    because ``search`` tokenizes explicit queries, not mined conversation:
    three ASCII characters keep real terms (rlm, api, cli), two characters
    keep short words of other scripts (мир), and single characters are
    terms only for CJK, where one character is a word.
    """
    terms: list[str] = []
    seen: set[str] = set()
    for run in _harness_query_runs(query.lower()):
        if _CJK_TERM_CHARS.search(run):
            # Bigrams keep whitespace-free CJK findable without single
            # characters matching too loosely.
            candidates = [run[i : i + 2] for i in range(len(run) - 1)] or [run]
        elif run.isascii():
            candidates = [run] if len(run) >= 3 else []
        else:
            # Other scripts space out words: lone characters match too
            # broadly, so two characters is the floor.
            candidates = [run] if len(run) >= 2 else []
        for term in candidates:
            if term not in seen:
                seen.add(term)
                terms.append(term)
    return terms


def _require_refinements_enabled() -> None:
    """Read the host's global-only master switch, without caching it."""
    try:
        document = json.loads((_agent_dir() / "settings.json").read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return
    value = document.get("harnessRefinements") if isinstance(document, dict) else None
    if value is False:
        raise RuntimeError("Harness refinements are disabled in /settings")


def _resolve_scope(global_: bool = False, group_: bool = False, extra: dict[str, Any] | None = None) -> HarnessScope:
    extra = dict(extra or {})
    if "global" in extra:
        value = extra.pop("global")
        if not isinstance(value, bool):
            raise TypeError(f"global must be a bool, got {type(value).__name__}")
        global_ = value
    if extra:
        unexpected = next(iter(extra))
        raise TypeError(f"unexpected keyword argument {unexpected!r}")
    if global_ and group_:
        raise ValueError("global_ and group_ are exclusive: a harness call targets one scope")
    return "global" if global_ else "group" if group_ else "local"


def _strip_scope_prefix(id: str | None, global_: bool, group_: bool) -> tuple[str | None, bool, bool]:
    # overview() displays entries as [local:id]/[group:id]/[global:id]; accept those ids
    # verbatim. A group:/global: prefix routes to that store unless the caller
    # already forced a scope.
    if isinstance(id, str):
        scope, sep, rest = id.partition(":")
        if sep and rest and scope in ("local", "group", "global") and not (global_ or group_):
            return rest, scope == "global", scope == "group"
        if sep and rest and scope in ("local", "group", "global"):
            return rest, global_, group_
    return id, global_, group_


def _session_group_dir() -> Path:
    """The harness store of this session's group, resolved on every call.

    The group label is stored in the database; a
    subagent's artifacts live under its root session's ``session-artifacts`` entry.
    """
    agent_dir = _agent_dir()
    session_dir = _env_dir("RLM_SESSION_DIR")
    parts: tuple[str, ...] = ()
    if session_dir:
        try:
            parts = Path(session_dir).expanduser().resolve().relative_to(agent_dir / "session-artifacts").parts
        except ValueError:
            parts = ()
    label = ""
    if parts:
        from . import db

        with contextlib.closing(db.connect()) as conn:
            row = conn.execute("SELECT label FROM agent_view_groups WHERE session_id = ?", (parts[0],)).fetchone()
        if row:
            label = row[0].strip()
    slug = re.sub(r"[^\w]+", "-", label).strip("-")
    if not slug:
        raise RuntimeError(
            "Group harness state requires the session to be in a group (set one in the agents view). "
            "Use global_=True or the local store instead."
        )
    return agent_dir / _DEFAULT_HARNESS_DIR_NAME / "groups" / slug


def _state_file(state_dir: str | Path | None = None, *, scope: HarnessScope = "local") -> Path:
    root: str | Path | None = state_dir
    if root is None:
        if scope == "group":
            root = _session_group_dir()
        else:
            root = _env_dir("RLM_GLOBAL_HARNESS_STATE_DIR") if scope == "global" else _env_dir("RLM_HARNESS_STATE_DIR")
    if root is None and scope == "local" and (session_dir := _env_dir("RLM_SESSION_DIR")):
        root = Path(session_dir) / _DEFAULT_HARNESS_DIR_NAME
    if root is None and scope == "local":
        raise RuntimeError(
            "Local harness state requires RLM_HARNESS_STATE_DIR or RLM_SESSION_DIR. "
            "Use get_harness_state(global_=True) for global state."
        )
    if root:
        return Path(root).expanduser().resolve() / _DEFAULT_FILE_NAME
    return _agent_dir() / _DEFAULT_HARNESS_DIR_NAME / _DEFAULT_FILE_NAME


@dataclass
class HarnessEntry:
    """A reusable prompt, memory, skill, or subagent record."""

    id: str
    kind: HarnessKind
    title: str
    content: str
    path: str = "general"
    scope: HarnessScope = "local"
    reference: dict[str, Any] = field(default_factory=dict)
    arguments: dict[str, Any] = field(default_factory=dict)
    metadata: dict[str, Any] = field(default_factory=dict)
    source: str = "agent"
    created_at: str = field(default_factory=_now)
    updated_at: str = field(default_factory=_now)
    version: int = 1


@dataclass
class RefinementEvent:
    """A recorded online harness-refinement pass."""

    id: str
    trigger: str
    changes: list[str]
    evidence: str = ""
    outcome: str = ""
    created_at: str = field(default_factory=_now)


_ENTRY_FIELDS = {field.name for field in fields(HarnessEntry)}
_REFINEMENT_FIELDS = {field.name for field in fields(RefinementEvent)}


def _validate_python_skill_reference(reference: dict[str, Any] | None, entry_name: str = "") -> dict[str, Any]:
    # Rejections name the entry so the caller can repair the right skill; the
    # suffix keeps the historical message text greppable.
    prefix = f"skill entry {entry_name!r} rejected: " if entry_name else ""

    def reject(message: str) -> None:
        raise ValueError(f"{prefix}{message}")

    if not isinstance(reference, dict):
        reject("skill entries require a Python reference")
    normalized = dict(reference)
    if normalized.get("type") != "python":
        reject("skill reference.type must be 'python'")
    if not any(isinstance(normalized.get(key), str) and normalized[key] for key in ("import", "python_import")):
        reject("skill reference requires a Python import")
    if not any(isinstance(normalized.get(key), str) and normalized[key] for key in ("callable", "call_pattern")):
        reject("skill reference requires a callable or call_pattern")
    return normalized


def _type_name(value: Any) -> str:
    if isinstance(value, list):
        return "a list"
    if value == "":
        return "an empty string"
    return type(value).__name__


def _describe_entry(id: Any, title: Any) -> str:
    """Best available entry name for rejection messages."""
    if isinstance(id, str) and id:
        return id
    if isinstance(title, str) and title:
        return title
    return "<unnamed>"


def _require_text(kind: str, entry_name: str, field: str, value: Any) -> None:
    if not isinstance(value, str) or not value:
        raise ValueError(
            f"{kind} entry {entry_name!r} rejected: {field} must be a non-empty string, got {_type_name(value)}"
        )


def _require_optional_text(kind: str, entry_name: str, field: str, value: Any) -> None:
    if value is not None:
        _require_text(kind, entry_name, field, value)


def _require_optional_record(kind: str, entry_name: str, field: str, value: Any) -> None:
    if value is not None and not isinstance(value, dict):
        raise ValueError(
            f"{kind} entry {entry_name!r} rejected: {field} must be a dict when provided, got {_type_name(value)}"
        )


def _factory_spec_argument(
    dag: Any, machine: Any
) -> "tuple[Any, Literal['dag', 'machine']]":
    """Pick the factory spec payload and its arguments key from the call.

    Supplying both forms at once is an error. A bare ``dag=None,
    machine=None`` passes ``None`` through in the dag slot so the write-time
    validation rejects it with the standard wording.
    """
    if dag is not None and machine is not None:
        raise ValueError("pass either dag or machine, not both")
    if machine is not None:
        return machine, "machine"
    return dag, "dag"


def _validate_factory_arguments(entry_name: str, arguments: dict[str, Any]) -> None:
    """Shared-path dry run for every factory write.

    ``create_factory``/``update_factory`` validate their own spec, but a
    generic ``create``/``update`` (or a refinement edit) writes
    ``arguments`` directly; an invalid spec must never reach the store
    through any writer, so the spec found in ``arguments`` is validated
    here too.
    """
    dag, machine = arguments.get("dag"), arguments.get("machine")
    if dag is not None and machine is not None:
        raise ValueError(f"factory entry {entry_name!r} rejected: pass either dag or machine, not both")
    spec = machine if machine is not None else dag
    if not isinstance(spec, dict):
        raise ValueError(
            f"factory entry {entry_name!r} rejected: factory entries require a dag or machine object in arguments"
        )
    errors = validate_factory_spec(spec)
    if errors:
        raise ValueError(f"factory entry {entry_name!r} rejected: {'; '.join(errors)}")


def _validate_entry_shape(
    kind: str,
    entry_id: Any,
    title: Any,
    content: Any,
    *,
    path: Any,
    reference: Any,
    arguments: Any,
    metadata: Any,
    source: Any,
    existing: "HarnessEntry | None",
) -> None:
    """Reject an invalid harness entry before anything is persisted.

    Every create/update/upsert write funnels through here, so a malformed
    entry (content as a list, title as a number) fails with an actionable
    error naming the entry and the field instead of being saved and later
    crashing the host digest that renders every session's system prompt.
    """
    entry_name = _describe_entry(entry_id, title)
    _require_text(kind, entry_name, "id", entry_id)
    _require_text(kind, entry_name, "title", title)
    _require_text(kind, entry_name, "content", content)
    _require_optional_text(kind, entry_name, "path", path)
    _require_optional_record(kind, entry_name, "reference", reference)
    _require_optional_record(kind, entry_name, "arguments", arguments)
    _require_optional_record(kind, entry_name, "metadata", metadata)
    _require_text(kind, entry_name, "source", source)
    if kind == "skill":
        if reference is None:
            # A new skill without a Python reference is invalid; an update that
            # omits it preserves the existing reference instead.
            if existing is None:
                raise ValueError(f"skill entry {entry_name!r} rejected: skill entries require a Python reference")
        else:
            _validate_python_skill_reference(reference, entry_name)
    if kind == "factory":
        # Every factory writer funnels through here, so the opt-in gate and
        # the spec dry run cover them all: create_factory validates, and the
        # generic create/update path (a refinement edit) gets the same
        # treatment. The gate comes first: while `factory.enabled` is off
        # (the default) every factory write refuses with the one disabled
        # message, before any spec work. A
        # NEW factory requires its spec (an arguments-less factory would
        # store an unusable entry that run() later rejects); an update that
        # omits arguments (None) preserves the stored spec and skips
        # validation, exactly like update_skill treats reference.
        require_factory_enabled()
        if arguments is None and existing is None:
            raise ValueError(
                f"factory entry {entry_name!r} rejected: factory entries require a dag or machine object in arguments"
            )
        if arguments is not None:
            _validate_factory_arguments(entry_name, arguments)


def _validate_refinement_event(trigger: Any, changes: Any, *, evidence: Any, outcome: Any) -> None:
    """Reject a refinement event whose persisted shape would break the digest."""
    if not isinstance(trigger, str) or not trigger:
        raise ValueError(f"refinement event rejected: trigger must be a non-empty string, got {_type_name(trigger)}")
    if isinstance(changes, str):
        if not changes:
            raise ValueError("refinement event rejected: changes must be a non-empty string or a list of strings")
    elif isinstance(changes, list):
        if not all(isinstance(change, str) and change for change in changes):
            raise ValueError("refinement event rejected: changes must be a list of non-empty strings")
    else:
        raise ValueError(
            f"refinement event rejected: changes must be a string or a list of strings, got {_type_name(changes)}"
        )
    if not isinstance(evidence, str):
        raise ValueError(f"refinement event rejected: evidence must be a string when provided, got {_type_name(evidence)}")
    if not isinstance(outcome, str):
        raise ValueError(f"refinement event rejected: outcome must be a string when provided, got {_type_name(outcome)}")


class HarnessState:
    """CRUD store for reset-free harness refinement state."""

    def __init__(
        self,
        file_path: str | Path | None = None,
        *,
        in_memory: bool = False,
        scope: HarnessScope = "local",
        local_write_error: str | None = None,
    ):
        # in_memory mode never resolves or touches a path. It is the safe fallback when
        # path resolution itself fails, so constructing it cannot re-raise that error.
        address = None if in_memory else (
            Path(file_path).expanduser().resolve() if file_path else _state_file(scope=scope)
        )
        identity = str(address).partition("#") if address else ("", "", "")
        if identity[1] and identity[0] == str(_agent_dir() / "beehive.db"):
            scope = identity[2].partition(":")[0]
        self.scope: HarnessScope = scope
        if identity[1] and identity[0] == str(_agent_dir() / "beehive.db"):
            self._db_scope = identity[2]
        elif address is None:
            self._db_scope = ""
        elif scope == "global":
            self._db_scope = "global"
        elif scope == "group":
            self._db_scope = f"group:{address.parent.name}"
        else:
            directory = address.parent
            session_dir = directory.parent if directory.name == _DEFAULT_HARNESS_DIR_NAME else directory
            self._db_scope = f"local:{session_dir.name}"
        self.file_path: Path | None = Path(f"{_agent_dir() / 'beehive.db'}#{self._db_scope}") if address else None
        self._conn = None
        # When set, local mutations raise instead of vanishing into a volatile
        # store; reads and global_=True delegation keep working.
        self._local_write_error = local_write_error
        self.entries: dict[HarnessKind, dict[str, HarnessEntry]] = {kind: {} for kind in _KINDS}
        self.refinements: list[RefinementEvent] = []
        self._target_state_dir: Path | None = None
        # The proxy's empty fallback must remain constructible for kernel API
        # introspection while disabled; every actual read/write still checks the gate.
        if not in_memory:
            self.load()

    def _ensure_local_writable(self) -> None:
        _require_refinements_enabled()
        if self._local_write_error is not None:
            raise RuntimeError(self._local_write_error)

    def _sync_from_disk(self) -> None:
        _require_refinements_enabled()
        if self.file_path is not None:
            self.load()

    def _read(self, conn: Any) -> None:
        entries: dict[HarnessKind, dict[str, HarnessEntry]] = {kind: {} for kind in _KINDS}
        for kind, payload in conn.execute(
            "SELECT kind, payload FROM harness_entries WHERE scope = ?", (self._db_scope,)
        ):
            if kind in entries:
                data = json.loads(payload)
                entries[kind][data["id"]] = HarnessEntry(**{k: v for k, v in data.items() if k in _ENTRY_FIELDS})
        self.entries = entries
        self.refinements = [
            RefinementEvent(**{k: v for k, v in json.loads(payload).items() if k in _REFINEMENT_FIELDS})
            for (payload,) in conn.execute(
                "SELECT payload FROM harness_refinements WHERE scope = ? ORDER BY seq", (self._db_scope,)
            )
        ]

    @contextlib.contextmanager
    def _locked(self) -> Iterator[None]:
        if self.file_path is None:
            yield
            return
        from . import db

        with db.write() as conn:
            self._conn = conn
            try:
                self._read(conn)
                self._before_entries = {(kind, id): asdict(entry) for kind, records in self.entries.items() for id, entry in records.items()}
                self._before_refinements = len(self.refinements)
                yield
            finally:
                self._conn = None

    def load(self) -> "HarnessState":
        _require_refinements_enabled()
        if self.file_path is not None:
            from . import db

            with contextlib.closing(db.connect()) as conn:
                conn.execute("BEGIN")
                self._read(conn)
        return self

    def _scope_target(
        self, global_: bool, group_: bool, extra: dict[str, Any] | None = None
    ) -> "HarnessState | None":
        scope = _resolve_scope(global_, group_, extra)
        if scope == "local":
            return None
        target = get_harness_state(state_dir=self._target_state_dir, global_=scope == "global", group_=scope == "group")
        if self.file_path is not None and target._db_scope == self._db_scope:
            return None
        return target

    def save(self) -> "HarnessState":
        _require_refinements_enabled()
        if self.file_path is None:
            return self
        if self._conn is None:
            raise RuntimeError("harness state transaction not acquired")
        current = {(kind, id): asdict(entry) for kind, records in self.entries.items() for id, entry in records.items()}
        for kind, id in self._before_entries.keys() - current.keys():
            self._conn.execute("DELETE FROM harness_entries WHERE scope = ? AND kind = ? AND id = ?", (self._db_scope, kind, id))
        for (kind, id), payload in current.items():
            if self._before_entries.get((kind, id)) != payload:
                self._conn.execute(
                    "INSERT INTO harness_entries(scope, kind, id, payload, updated_at) VALUES (?, ?, ?, ?, ?) "
                    "ON CONFLICT(scope, kind, id) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at",
                    (self._db_scope, kind, id, json.dumps(payload, ensure_ascii=False), payload["updated_at"]),
                )
        for event in self.refinements[self._before_refinements:]:
            self._conn.execute(
                "INSERT INTO harness_refinements(scope, seq, id, payload) VALUES (?, (SELECT COALESCE(MAX(seq), 0) + 1 FROM harness_refinements WHERE scope = ?), ?, ?)",
                (self._db_scope, self._db_scope, event.id, json.dumps(asdict(event), ensure_ascii=False)),
            )
        return self

    def upsert(
        self,
        kind: HarnessKind,
        title: str,
        content: str,
        *,
        id: str | None = None,
        path: str = "general",
        reference: dict[str, Any] | None = None,
        arguments: dict[str, Any] | None = None,
        metadata: dict[str, Any] | None = None,
        source: str = "agent",
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        id, global_, group_ = _strip_scope_prefix(id, global_, group_)
        if target := self._scope_target(global_, group_, kwargs):
            return target.upsert(
                kind,
                title,
                content,
                id=id,
                path=path,
                reference=reference,
                arguments=arguments,
                metadata=metadata,
                source=source,
            )
        self._ensure_local_writable()
        with self._locked():
            return self._upsert(
                kind,
                title,
                content,
                id=id,
                path=path,
                reference=reference,
                arguments=arguments,
                metadata=metadata,
                source=source,
            )

    def _upsert(
        self,
        kind: HarnessKind,
        title: str,
        content: str,
        *,
        id: str | None = None,
        path: str | None = None,
        reference: dict[str, Any] | None = None,
        arguments: dict[str, Any] | None = None,
        metadata: dict[str, Any] | None = None,
        source: str = "agent",
    ) -> HarnessEntry:
        # Caller is responsible for syncing from disk first. create()/update() sync
        # once and then call this directly so their existence check and the write are
        # not separated by a second reload (which could turn create-or-fail into a
        # silent update).
        if kind not in self.entries:
            raise ValueError(f"unknown harness kind {kind!r}; expected one of {_KINDS}")

        # Guard before the id slug and the dict lookup: a non-string title or a
        # non-string id (falsy ids included, which the slug fallback would
        # silently collapse) must fail with a clear rejection, not an
        # AttributeError inside slug normalization or a TypeError from the lookup.
        _require_text(kind, _describe_entry(id, title), "title", title)
        if id is not None:
            _require_text(kind, _describe_entry(id, title), "id", id)
        entry_id = id or _slug(title, kind)
        existing = self.entries[kind].get(entry_id)
        _validate_entry_shape(
            kind,
            entry_id,
            title,
            content,
            path=path,
            reference=reference,
            arguments=arguments,
            metadata=metadata,
            source=source,
            existing=existing,
        )
        if existing:
            existing.title = title
            existing.content = content
            # Preserve path/reference/arguments/metadata when the caller omits them
            # (None) so updating only an entry's title or content does not reset its
            # grouping path or wipe a skill's reference/argument contract. An explicit
            # value (including {}) still overwrites.
            if path is not None:
                existing.path = path
            if reference is not None:
                existing.reference = dict(reference)
            if arguments is not None:
                # Factory specs are deep-copied: the nested dag/machine object
                # is caller-owned, and a later mutation must never change the
                # stored (validated) spec without a write-time dry run.
                existing.arguments = copy.deepcopy(arguments) if kind == "factory" else dict(arguments)
            if metadata is not None:
                existing.metadata = dict(metadata)
            existing.source = source
            existing.updated_at = _now()
            existing.version += 1
            entry = existing
        else:
            entry = HarnessEntry(
                id=entry_id,
                kind=kind,
                title=title,
                content=content,
                path=path if path is not None else "general",
                scope=self.scope,
                reference=dict(reference or {}),
                arguments=copy.deepcopy(arguments or {}) if kind == "factory" else dict(arguments or {}),
                metadata=dict(metadata or {}),
                source=source,
            )
            self.entries[kind][entry_id] = entry
        self.save()
        return entry

    def get(
        self,
        kind: HarnessKind,
        id: str,
        *,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry | None:
        id, global_, group_ = _strip_scope_prefix(id, global_, group_)
        if target := self._scope_target(global_, group_, kwargs):
            return target.get(kind, id)
        self._sync_from_disk()
        if kind not in self.entries:
            raise ValueError(f"unknown harness kind {kind!r}; expected one of {_KINDS}")
        return self.entries[kind].get(id)

    def delete(self, kind: HarnessKind, id: str, *, global_: bool = False, group_: bool = False, **kwargs: Any) -> bool:
        id, global_, group_ = _strip_scope_prefix(id, global_, group_)
        if target := self._scope_target(global_, group_, kwargs):
            return target.delete(kind, id)
        self._ensure_local_writable()
        with self._locked():
            if kind not in self.entries:
                raise ValueError(f"unknown harness kind {kind!r}; expected one of {_KINDS}")
            if id not in self.entries[kind]:
                return False
            del self.entries[kind][id]
            self.save()
            return True

    def list(
        self,
        kind: HarnessKind | None = None,
        *,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> list[HarnessEntry]:
        if target := self._scope_target(global_, group_, kwargs):
            return target.list(kind)
        self._sync_from_disk()
        kinds = [kind] if kind else list(_KINDS)
        records: list[HarnessEntry] = []
        for current_kind in kinds:
            if current_kind not in self.entries:
                raise ValueError(f"unknown harness kind {current_kind!r}; expected one of {_KINDS}")
            records.extend(self.entries[current_kind].values())
        return sorted(records, key=lambda entry: (entry.kind, entry.path, entry.title, entry.id))

    def create(
        self,
        kind: HarnessKind,
        title: str,
        content: str,
        *,
        id: str | None = None,
        path: str = "general",
        reference: dict[str, Any] | None = None,
        arguments: dict[str, Any] | None = None,
        metadata: dict[str, Any] | None = None,
        source: str = "agent",
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        id, global_, group_ = _strip_scope_prefix(id, global_, group_)
        if target := self._scope_target(global_, group_, kwargs):
            return target.create(
                kind,
                title,
                content,
                id=id,
                path=path,
                reference=reference,
                arguments=arguments,
                metadata=metadata,
                source=source,
            )
        self._ensure_local_writable()
        with self._locked():
            if kind not in self.entries:
                raise ValueError(f"unknown harness kind {kind!r}; expected one of {_KINDS}")
            _require_text(kind, _describe_entry(id, title), "title", title)
            if id is not None:
                _require_text(kind, _describe_entry(id, title), "id", id)
            entry_id = id or _slug(title, kind)
            if entry_id in self.entries[kind]:
                raise ValueError(f"{kind} entry {entry_id!r} already exists")
            return self._upsert(
                kind,
                title,
                content,
                id=entry_id,
                path=path,
                reference=reference,
                arguments=arguments,
                metadata=metadata,
                source=source,
            )

    def update(
        self,
        kind: HarnessKind,
        id: str,
        title: str,
        content: str,
        *,
        path: str | None = None,
        reference: dict[str, Any] | None = None,
        arguments: dict[str, Any] | None = None,
        metadata: dict[str, Any] | None = None,
        source: str = "agent",
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        id, global_, group_ = _strip_scope_prefix(id, global_, group_)
        if target := self._scope_target(global_, group_, kwargs):
            return target.update(
                kind,
                id,
                title,
                content,
                path=path,
                reference=reference,
                arguments=arguments,
                metadata=metadata,
                source=source,
            )
        self._ensure_local_writable()
        with self._locked():
            if kind not in self.entries:
                raise ValueError(f"unknown harness kind {kind!r}; expected one of {_KINDS}")
            _require_text(kind, _describe_entry(id, title), "id", id)
            if id not in self.entries[kind]:
                raise ValueError(f"{kind} entry {id!r} does not exist")
            return self._upsert(
                kind,
                title,
                content,
                id=id,
                path=path,
                reference=reference,
                arguments=arguments,
                metadata=metadata,
                source=source,
            )

    def create_memory(
        self,
        title: str,
        content: str,
        *,
        id: str | None = None,
        path: str = "general",
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        return self.create(
            "memory",
            title,
            content,
            id=id,
            path=path,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def update_memory(
        self,
        id: str,
        title: str,
        content: str,
        *,
        path: str | None = None,
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        return self.update(
            "memory",
            id,
            title,
            content,
            path=path,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def delete_memory(self, id: str, *, global_: bool = False, group_: bool = False, **kwargs: Any) -> bool:
        return self.delete("memory", id, global_=global_, group_=group_, **kwargs)

    def create_prompt_note(
        self,
        title: str,
        content: str,
        *,
        id: str | None = None,
        path: str = "policy",
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        return self.create(
            "prompt",
            title,
            content,
            id=id,
            path=path,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def update_prompt_note(
        self,
        id: str,
        title: str,
        content: str,
        *,
        path: str | None = None,
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        return self.update(
            "prompt",
            id,
            title,
            content,
            path=path,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def delete_prompt_note(self, id: str, *, global_: bool = False, group_: bool = False, **kwargs: Any) -> bool:
        return self.delete("prompt", id, global_=global_, group_=group_, **kwargs)

    def create_skill(
        self,
        title: str,
        content: str,
        *,
        id: str | None = None,
        path: str = "general",
        reference: dict[str, Any] | None = None,
        arguments: dict[str, Any] | None = None,
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        return self.create(
            "skill",
            title,
            content,
            id=id,
            path=path,
            reference=_validate_python_skill_reference(reference, _describe_entry(id, title)),
            arguments=arguments,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def update_skill(
        self,
        id: str,
        title: str,
        content: str,
        *,
        path: str | None = None,
        reference: dict[str, Any] | None = None,
        arguments: dict[str, Any] | None = None,
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        # Only validate a reference when one is supplied; omitting it preserves the
        # existing reference (see _upsert) rather than forcing every title/content-only
        # update to re-send the full Python reference.
        validated_reference = (
            _validate_python_skill_reference(reference, _describe_entry(id, title)) if reference is not None else None
        )
        return self.update(
            "skill",
            id,
            title,
            content,
            path=path,
            reference=validated_reference,
            arguments=arguments,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def delete_skill(self, id: str, *, global_: bool = False, group_: bool = False, **kwargs: Any) -> bool:
        return self.delete("skill", id, global_=global_, group_=group_, **kwargs)

    def create_subagent(
        self,
        title: str,
        content: str,
        *,
        id: str | None = None,
        path: str = "general",
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        return self.create(
            "subagent",
            title,
            content,
            id=id,
            path=path,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def update_subagent(
        self,
        id: str,
        title: str,
        content: str,
        *,
        path: str | None = None,
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        return self.update(
            "subagent",
            id,
            title,
            content,
            path=path,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def delete_subagent(self, id: str, *, global_: bool = False, group_: bool = False, **kwargs: Any) -> bool:
        return self.delete("subagent", id, global_=global_, group_=group_, **kwargs)

    def create_factory(
        self,
        title: str,
        content: str,
        *,
        id: str | None = None,
        path: str = "general",
        dag: dict[str, Any] | None = None,
        machine: dict[str, Any] | None = None,
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        # The opt-in gate precedes the dry run, so a disabled factory
        # refuses with the one disabled message whatever the spec looks like.
        require_factory_enabled()
        # Write-time dry run: an invalid spec (either form) never reaches the
        # store. The spec is deep-copied before storing: mutating the caller's
        # dict after creation must not change the live entry (a later update
        # that omits both forms would preserve the mutated, unvalidated spec).
        spec, key = _factory_spec_argument(dag, machine)
        errors = validate_factory_spec(spec)
        if errors:
            raise ValueError("; ".join(errors))
        return self.create(
            "factory",
            title,
            content,
            id=id,
            path=path,
            arguments={key: copy.deepcopy(spec)},
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def update_factory(
        self,
        id: str,
        title: str,
        content: str,
        *,
        path: str | None = None,
        dag: dict[str, Any] | None = None,
        machine: dict[str, Any] | None = None,
        metadata: dict[str, Any] | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> HarnessEntry:
        # The opt-in gate precedes the spec and existence checks, so a
        # disabled factory refuses with the one disabled message whatever the
        # update carries.
        require_factory_enabled()
        # Only validate a spec when one is supplied; omitting both preserves the
        # stored arguments (see _upsert) rather than forcing every title/content
        # update to re-send the full spec, exactly like update_skill treats reference.
        if dag is not None or machine is not None:
            spec, key = _factory_spec_argument(dag, machine)
            errors = validate_factory_spec(spec)
            if errors:
                raise ValueError("; ".join(errors))
            arguments = {key: copy.deepcopy(spec)}
        else:
            arguments = None
        return self.update(
            "factory",
            id,
            title,
            content,
            path=path,
            arguments=arguments,
            metadata=metadata,
            global_=global_,
            group_=group_,
            **kwargs,
        )

    def delete_factory(self, id: str, *, global_: bool = False, group_: bool = False, **kwargs: Any) -> bool:
        return self.delete("factory", id, global_=global_, group_=group_, **kwargs)

    def record_refinement(
        self,
        trigger: str,
        changes: list[str] | str,
        *,
        evidence: str = "",
        outcome: str = "",
        id: str | None = None,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> RefinementEvent:
        if target := self._scope_target(global_, group_, kwargs):
            return target.record_refinement(trigger, changes, evidence=evidence, outcome=outcome, id=id)
        self._ensure_local_writable()
        with self._locked():
            _validate_refinement_event(trigger, changes, evidence=evidence, outcome=outcome)
            if id is not None and (not isinstance(id, str) or not id):
                raise ValueError(
                    f"refinement event rejected: id must be a non-empty string when provided, got {_type_name(id)}"
                )
            event_id = id or f"refine_{len(self.refinements) + 1:04d}"
            normalized_changes = [changes] if isinstance(changes, str) else list(changes)
            event = RefinementEvent(
                id=event_id,
                trigger=trigger,
                changes=normalized_changes,
                evidence=evidence,
                outcome=outcome,
            )
            self.refinements.append(event)
            self.save()
            return event

    def plan_refinement(
        self,
        observation: str,
        *,
        failing_component: str = "",
        next_step: str = "",
    ) -> list[str]:
        target = f" for {failing_component}" if failing_component else ""
        plan = [
            f"Diagnose the repeated failure or opportunity{target}: {observation}",
            "Update the smallest useful prompt note, memory item, skill, or subagent spec.",
            "Run the next action with the changed harness state, then record the outcome.",
        ]
        if next_step:
            plan.append(f"Immediate validation step: {next_step}")
        return plan

    def overview(
        self,
        *,
        max_entries_per_kind: int = 20,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> str:
        if target := self._scope_target(global_, group_, kwargs):
            return target.overview(max_entries_per_kind=max_entries_per_kind)
        self._sync_from_disk()
        lines = [
            f"Harness state ({self.scope}): {self.file_path}",
            "Call contract: installed Python skills use await <skill_import>(...) or a matching shell CLI; "
            "harness skill entries are Python REPL skills and must include a Python reference plus arguments. "
            "Spawn a subagent spec by composing a concise task prompt and calling "
            "handle = await rlm.spawn('sub-task', name='worker'); admission returns immediately with rlm_child_id, name, session_dir, "
            "and model, never the child's answer. Results arrive only through explicit agent_message replies or "
            "files; children reply with await agent_message.send(message, receiver_role='parent'). Use "
            "await rlm.list_subagents() to recover direct child handles and await agent_message.send(..., "
            "receiver_role='child', receiver_name=handle.name) for follow-ups.",
            "Factory entries declare validated state-machine workflows of subagent states in arguments['machine'] "
            "(the original DAG sugar in arguments['dag'] compiles to machine form): manage them with "
            "create_factory/update_factory/delete_factory (create_factory validates either form at write time); run "
            "them with await rlm.factory.run(\"<id>\"), watch with await rlm.factory.status(run_id), stop with "
            "await rlm.factory.stop(run_id), and resume an escalate-paused run with "
            "await rlm.factory.resume(run_id).",
        ]
        for kind in _KINDS:
            records = self.list(kind)[:max_entries_per_kind]
            lines.append(f"{kind}: {len(self.entries[kind])}")
            for entry in records:
                summary = entry.content.strip().replace("\n", " ")
                if len(summary) > 120:
                    summary = f"{summary[:117]}..."
                argument_summary = ""
                if entry.kind == "skill" and entry.arguments:
                    argument_text = json.dumps(entry.arguments, ensure_ascii=False, sort_keys=True)
                    if len(argument_text) > 120:
                        argument_text = f"{argument_text[:117]}..."
                    argument_summary = f" args={argument_text}"
                reference_summary = ""
                if entry.kind == "skill" and entry.reference:
                    reference_text = json.dumps(entry.reference, ensure_ascii=False, sort_keys=True)
                    if len(reference_text) > 120:
                        reference_text = f"{reference_text[:117]}..."
                    reference_summary = f" ref={reference_text}"
                lines.append(
                    f"  - [{entry.scope}:{entry.id}] {entry.title} ({entry.path}, v{entry.version})"
                    f"{reference_summary}{argument_summary}: {summary}"
                )
            overflow = len(self.entries[kind]) - len(records)
            if overflow > 0:
                lines.append(f"  - +{overflow} more")
        if self.refinements:
            lines.append(f"refinements: {len(self.refinements)}")
            for event in self.refinements[-5:]:
                lines.append(f"  - [{event.id}] {event.trigger}: {', '.join(event.changes)}")
        else:
            lines.append("refinements: 0")
        return "\n".join(lines)

    def search(
        self,
        query: str,
        kind: HarnessKind | None = None,
        limit: int = 10,
        *,
        global_: bool = False,
        group_: bool = False,
        **kwargs: Any,
    ) -> list[HarnessEntry]:
        """Return harness entries ranked by weighted term overlap with *query*.

        Terms are scored against an entry's title, content, path, and id;
        matches in more distinct fields count more. Each matched term is
        discounted by its document frequency across the ranked corpus
        (tf-idf style, ``weight * log(1 + N / df)``), so a rare,
        distinctive term outranks terms present in most entries.
        """
        if target := self._scope_target(global_, group_, kwargs):
            return target.search(query, kind=kind, limit=limit)
        self._sync_from_disk()
        if not isinstance(query, str):
            raise TypeError(f"query must be str, got {type(query).__name__}")
        if not isinstance(limit, int) or isinstance(limit, bool) or limit < 1:
            raise TypeError("limit must be a positive int")
        terms = _harness_query_terms(query)
        if not terms:
            return []

        entries = self.list(kind, **kwargs) if kind is not None else self.list(None, **kwargs)

        # Document frequency per term over the ranked corpus: a term in
        # every entry weighs log(2), a term in one entry of N weighs
        # log(1 + N), so rare distinctive terms outrank ubiquitous ones.
        matches: dict[str, int] = {term: 0 for term in terms}
        for entry in entries:
            title = entry.title.lower()
            content = entry.content.lower()
            path_and_id = f"{entry.path} {entry.id}".lower()
            for term in terms:
                if term in title or term in content or term in path_and_id:
                    matches[term] += 1
        term_idf = {
            term: math.log(1 + len(entries) / count)
            for term, count in matches.items()
            if count > 0
        }

        def score(entry: HarnessEntry) -> float:
            title = entry.title.lower()
            content = entry.content.lower()
            path_and_id = f"{entry.path} {entry.id}".lower()
            total = 0.0
            for term, idf in term_idf.items():
                fields = (1 if term in title else 0) + (1 if term in content else 0) + (
                    1 if term in path_and_id else 0
                )
                if fields:
                    total += idf * (1 + (fields - 1) * 0.5)
            return total

        def recency(entry: HarnessEntry) -> str:
            return entry.updated_at if isinstance(entry.updated_at, str) else ""

        ranked = sorted(entries, key=lambda e: (score(e), recency(e)), reverse=True)
        ranked = [e for e in ranked if score(e) > 0]
        return ranked[:limit]

    def snapshot(self, *, global_: bool = False, group_: bool = False, **kwargs: Any) -> dict[str, Any]:
        if target := self._scope_target(global_, group_, kwargs):
            return target.snapshot()
        self._sync_from_disk()
        return {
            "file_path": str(self.file_path),
            "scope": self.scope,
            "entries": {
                kind: {entry_id: asdict(entry) for entry_id, entry in records.items()}
                for kind, records in self.entries.items()
            },
            "refinements": [asdict(event) for event in self.refinements],
        }


def get_harness_state(
    state_dir: str | Path | None = None, *, global_: bool = False, group_: bool = False, **kwargs: Any
) -> HarnessState:
    """Return the cached local harness state, or the group or global one when requested."""
    _require_refinements_enabled()
    scope = _resolve_scope(global_, group_, kwargs)
    file_path = _state_file(state_dir, scope=scope)
    cache_key = (_agent_dir(), file_path, scope)
    state = _state_cache.get(cache_key)
    if state is None:
        state = HarnessState(file_path, scope=scope)
        # Recorded at construction only: an instance created from env defaults must
        # keep targeting the env-resolved group and global stores even when a later explicit
        # state_dir call aliases the same local file. An explicit dir that merely
        # aliases the env resolution must not sandbox later global_=True or group_=True
        # writes either, so pin only when the explicit dir actually diverges.
        if state_dir is not None:
            try:
                env_file: Path | None = _state_file(scope=scope)
            except RuntimeError:
                env_file = None
            if file_path != env_file:
                state._target_state_dir = Path(state_dir).expanduser().resolve()
        _state_cache[cache_key] = state
    return state


__all__ = [
    "HarnessEntry",
    "HarnessKind",
    "HarnessScope",
    "HarnessState",
    "RefinementEvent",
    "get_harness_state",
]
