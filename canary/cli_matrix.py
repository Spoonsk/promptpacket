#!/usr/bin/env python3
"""CLI feature canary matrix for promptpacket (issue #102).

Python 3 standard library only. Runs the built promptpacket binary against the
synthetic fixture tree under ``canary/fixtures/`` and throwaway local git
repositories/bare remotes created inside one temporary work directory. No
network call and no repository secret is needed or used.

Every scenario has deterministic pass/fail assertions and emits value-free,
bounded diagnostics: prompts, provider keys/tokens, synthetic secret markers
and temporary paths are never printed to stdout/stderr or written to the
summary file. All temporary repositories, bare remotes, branches, notes and
work directories are removed in a ``finally`` block even on failure; a cleanup
failure turns a successful run into failure.

Usage:
  go build -trimpath -o dist/promptpacket ./cmd/promptpacket
  PROMPTPACKET_BIN=dist/promptpacket python3 canary/cli_matrix.py

Environment:
  PROMPTPACKET_BIN                  built promptpacket binary (default: PATH lookup)
  PROMPTPACKET_CANARY_SUMMARY_FILE  optional bounded single-line summary file
  PROMPTPACKET_CANARY_SIMULATE_FAILURE
                                    fixed value-free simulated failure (verification)
  PROMPTPACKET_CLI_MATRIX_SKIP      truthy -> clean skip (local/verification only)
"""

import datetime
import hashlib
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile

PREFIX = "cli-feature-canary"
SUMMARY_MAX_LENGTH = 400
SIMULATED_FAILURE_MESSAGE = "canary: FAIL: simulated canary failure (manual dispatch input)"
GIT_NOTE_REF = "refs/notes/promptpacket"
SKIP_ENV = "PROMPTPACKET_CLI_MATRIX_SKIP"

# Synthetic fixture markers/secrets that must never leak into emitted output.
# Every value is synthetic marker data from canary/fixtures (never real).
SENSITIVE_LITERALS = (
    "sk-CORPUSfakeCORPUSfake",
    "ghp_CORPUSfakeCORPUSfakeCORPUSfake",
    "sk-CORPUSfakekey000000000000000000000000",
    "CANARYRULE_FAKEAAAAAAAA",
    "CANARYRULE_FAKE1234567890AZ",
    "CANARYRULEMISS_FAKEAAAAAAAA",
)
SENSITIVE_PATTERNS = (
    re.compile(r"sk-CORPUS[A-Za-z0-9]+"),
    re.compile(r"ghp_CORPUS[A-Za-z0-9]+"),
    re.compile(r"CANARYRULE(?:MISS)?_[A-Za-z0-9_]+"),
    re.compile(r"CANARY-CAPTURE-[A-Za-z0-9-]+"),
    re.compile(r"CANARY-FIXTURE-[A-Za-z0-9-]+"),
    re.compile(r"CANARY-FEATURE-[A-Za-z0-9-]+"),
)

# Synthetic prompt markers used by the fixtures and this matrix (for assertions).
OPENCODE_MARKER = "CANARY-CAPTURE-OPENCODE"
OPENCODE_ORCH_MARKER = "CANARY-CAPTURE-OPENCODE-ORCH"
COPILOT_MARKER = "CANARY-CAPTURE-COPILOTCLI"
COPILOT_SECOND_MARKER = "CANARY-CAPTURE-COPILOTCLI-SECOND"
COPILOT_REASONING_MARKER = "CANARY-CAPTURE-COPILOTCLI-REASONING"
COPILOT_REASONING_SECOND_MARKER = "CANARY-CAPTURE-COPILOTCLI-REASONING-SECOND"
CLAUDECODE_MARKER = "CANARY-CAPTURE-CLAUDECODE"
CLAUDECODE_REASONING_MARKER = "CANARY-CAPTURE-CLAUDECODE-REASONING"
CLAUDECODE_MALFORMED_MARKER = "CANARY-CAPTURE-CLAUDECODE-MALFORMED"
FAKE_PROVIDER_KEY = "sk-CORPUSfakeCORPUSfake"
FAKE_PROVIDER_TOKEN = "ghp_CORPUSfakeCORPUSfakeCORPUSfake"
REDACTED_API_KEY = "[REDACTED:api-key]"

LONG_START = "CANARY-FIXTURE-LONG-REASONING-START"
LONG_END = "CANARY-FIXTURE-LONG-REASONING-END"
LONG_PROMPT = "CANARY-FIXTURE-LONG-REASONING-PROMPT"

FEATURE_HUMAN = "CANARY-FEATURE-MATRIX-HUMAN"
FEATURE_AUTHOR_A = "CANARY-FEATURE-MATRIX-AUTHOR-A"
FEATURE_AUTHOR_B = "CANARY-FEATURE-MATRIX-AUTHOR-B"
FEATURE_HISTORY = "CANARY-FEATURE-MATRIX-HISTORY"

SKILL_NAMES = (
    "promptpacket-review",
    "promptpacket-skill-miner",
    "promptpacket-decision-miner",
    "promptpacket-friction-map",
    "promptpacket-onboarding-tour",
)
SKILL_HARNESSES = (
    ".opencode/skills",
    ".claude/skills",
    ".github/skills",
)


class MatrixError(Exception):
    exit_code = 1

    def __init__(self, message):
        super().__init__(message)
        self.message = message


class ConfigError(MatrixError):
    exit_code = 2


def sanitize(text, workdir=None):
    """Scrub synthetic prompts/secrets, paths and oversized output."""
    result = "" if text is None else str(text)
    try:
        repo_root = repository_root()
    except Exception:
        repo_root = ""
    if repo_root:
        for variant in sorted(
            {
                repo_root,
                os.path.abspath(repo_root),
                repo_root.replace("\\", "/"),
                repo_root.replace("/", "\\"),
            },
            key=len,
            reverse=True,
        ):
            if variant:
                result = result.replace(variant, "<repo>")
    if workdir:
        variants = {
            workdir,
            os.path.abspath(workdir),
            workdir.replace("\\", "/"),
            workdir.replace("/", "\\"),
        }
        try:
            real = os.path.realpath(workdir)
            variants.update({real, real.replace("\\", "/")})
        except Exception:
            pass
        for variant in sorted((v for v in variants if v), key=len, reverse=True):
            result = result.replace(variant, "<tmp>")
    for literal in SENSITIVE_LITERALS:
        result = result.replace(literal, "[REDACTED]")
    for pattern in SENSITIVE_PATTERNS:
        result = pattern.sub("[REDACTED]", result)
    return result


def emit(message, stream=None, workdir=None):
    print(sanitize(message, workdir), file=stream or sys.stdout, flush=True)


def emit_err(message, workdir=None):
    emit(message, stream=sys.stderr, workdir=workdir)


def env_str(name, default=""):
    value = os.environ.get(name)
    if value is None:
        return default
    return value.strip()


def simulated_failure_requested():
    return env_str("PROMPTPACKET_CANARY_SIMULATE_FAILURE").lower() in ("1", "true", "yes", "on")


def skip_requested():
    return env_str(SKIP_ENV).lower() in ("1", "true", "yes", "on")


def write_summary(message):
    path = env_str("PROMPTPACKET_CANARY_SUMMARY_FILE")
    if not path:
        return
    line = sanitize(message)
    line = " ".join(line.split())
    if len(line) > SUMMARY_MAX_LENGTH:
        line = line[: SUMMARY_MAX_LENGTH - 3] + "..."
    try:
        parent = os.path.dirname(path)
        if parent:
            os.makedirs(parent, exist_ok=True)
        with open(path, "w", encoding="utf-8", newline="\n") as handle:
            handle.write(line + "\n")
    except Exception:
        emit_err(PREFIX + ": warning: could not write matrix summary file")


def resolve_binary():
    candidate = env_str("PROMPTPACKET_BIN") or "promptpacket"
    if os.path.dirname(candidate):
        path = os.path.abspath(candidate)
        if not os.path.isfile(path):
            raise ConfigError("promptpacket binary not found at PROMPTPACKET_BIN")
        return path
    found = shutil.which(candidate)
    if not found:
        raise ConfigError("promptpacket binary not found on PATH (set PROMPTPACKET_BIN)")
    return os.path.abspath(found)


def repository_root():
    return os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def fixtures_root():
    return os.path.join(repository_root(), "canary", "fixtures")


def rmtree_force(path):
    """Remove a temp tree, clearing read-only bits (git objects on Windows)."""
    def handle_error(func, failed_path, exc):
        try:
            os.chmod(failed_path, stat.S_IRWXU)
        except Exception:
            pass
        func(failed_path)

    if sys.version_info >= (3, 12):
        shutil.rmtree(path, onexc=handle_error)
    else:
        shutil.rmtree(path, onerror=handle_error)


def cleanup_workdir(workdir):
    if not workdir or not os.path.exists(workdir):
        return ""
    try:
        rmtree_force(workdir)
    except Exception as exc:
        return "removing temporary directory failed (%s)" % exc.__class__.__name__
    if os.path.exists(workdir):
        return "temporary directory still exists after removal"
    return ""


class ProcResult:
    def __init__(self, code, stdout, stderr):
        self.code = code
        self.stdout = stdout
        self.stderr = stderr


def run_process(cmd, cwd, env, label):
    try:
        proc = subprocess.run(
            cmd,
            cwd=cwd,
            env=env,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
    except OSError as exc:
        raise MatrixError("%s could not start (%s)" % (label, exc.__class__.__name__))
    return ProcResult(
        proc.returncode,
        proc.stdout.decode("utf-8", "replace"),
        proc.stderr.decode("utf-8", "replace"),
    )


def check(condition, message):
    if not condition:
        raise MatrixError(message)


def check_contains(text, label, checks):
    for description, needle in checks:
        if needle not in text:
            raise MatrixError("%s missing %s" % (label, description))


def check_absent(text, label, checks):
    for description, needle in checks:
        if needle in text:
            raise MatrixError("%s unexpectedly contains %s" % (label, description))


def safe_detail(result, workdir=None, limit=240):
    """Bounded, sanitized stderr/stdout excerpt for value-free diagnostics."""
    for candidate in (result.stderr, result.stdout):
        cleaned = " ".join(sanitize(candidate, workdir).split())
        if cleaned:
            if len(cleaned) > limit:
                cleaned = cleaned[: limit - 3] + "..."
            return cleaned
    return ""


def parse_json(text, label):
    try:
        return json.loads(text)
    except Exception:
        raise MatrixError("%s output is not valid JSON" % label)


def recent_timestamp(hours_ago=1):
    moment = datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(hours=hours_ago)
    return moment.strftime("%Y-%m-%dT%H:%M:%S.000Z")


def current_iso(hours_ahead=0):
    moment = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=hours_ahead)
    return moment.strftime("%Y-%m-%dT%H:%M:%SZ")


def build_child_env(workdir):
    env = {}
    for key, value in os.environ.items():
        upper = key.upper()
        if upper.startswith(
            (
                "GIT_",
                "GH_",
                "GITHUB_",
                "AZURE_",
                "SYSTEM_",
                "BUILD_",
                "PR_",
                "PROMPTPACKET_",
                "OPENCODE_",
                "CLAUDE_",
            )
        ) or upper in (
            "APPDATA",
            "LOCALAPPDATA",
            "XDG_CONFIG_HOME",
            "XDG_DATA_HOME",
            "HOME",
            "USERPROFILE",
            "TEMP",
            "TMP",
            "TMPDIR",
        ):
            continue
        env[key] = value
    home = os.path.join(workdir, "home")
    temp = os.path.join(workdir, "tmp")
    appdata = os.path.join(home, "AppData", "Roaming")
    localappdata = os.path.join(home, "AppData", "Local")
    for directory in (
        home,
        temp,
        appdata,
        localappdata,
        os.path.join(home, ".config"),
        os.path.join(home, ".local", "share"),
    ):
        os.makedirs(directory, exist_ok=True)
    gitconfig = os.path.join(workdir, "gitconfig")
    with open(gitconfig, "w", encoding="utf-8") as handle:
        handle.write("")
    env.update(
        {
            "HOME": home,
            "USERPROFILE": home,
            "XDG_CONFIG_HOME": os.path.join(home, ".config"),
            "XDG_DATA_HOME": os.path.join(home, ".local", "share"),
            "APPDATA": appdata,
            "LOCALAPPDATA": localappdata,
            "TEMP": temp,
            "TMP": temp,
            "TMPDIR": temp,
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_GLOBAL": gitconfig,
            "GIT_TERMINAL_PROMPT": "0",
            "GIT_AUTHOR_NAME": "Synthetic Canary",
            "GIT_AUTHOR_EMAIL": "canary@example.invalid",
            "GIT_COMMITTER_NAME": "Synthetic Canary",
            "GIT_COMMITTER_EMAIL": "canary@example.invalid",
            "PYTHONIOENCODING": "utf-8",
            "PYTHONDONTWRITEBYTECODE": "1",
        }
    )
    # Provide a valid empty machine-layer config in the isolated user config
    # dir on every platform. The os.UserConfigDir paths differ by OS; writing
    # all candidates avoids an absent-path read differing across Windows/Unix.
    machine_config_dirs = [
        os.path.join(appdata, "promptpacket"),
        os.path.join(home, ".config", "promptpacket"),
        os.path.join(home, "Library", "Application Support", "promptpacket"),
    ]
    for directory in machine_config_dirs:
        os.makedirs(directory, exist_ok=True)
        with open(os.path.join(directory, "config.json"), "w", encoding="utf-8", newline="\n") as handle:
            handle.write('{"settings": {}}\n')
    return env


class Context:
    def __init__(self, workdir, binary, python, fixtures, fail_after=None):
        self.workdir = workdir
        self.binary = binary
        self.python = python
        self.fixtures = fixtures
        self.fail_after = fail_after
        self.repo_root = repository_root()
        self.env = build_child_env(workdir)

    def with_env(self, base=None, **overrides):
        env = dict(base if base is not None else self.env)
        for key, value in overrides.items():
            if value is None:
                env.pop(key, None)
            else:
                env[key] = value
        return env

    def git(self, args, cwd, env=None, expect=0, label=None):
        result = run_process(["git"] + list(args), cwd, env or self.env, label or ("git " + (args[0] if args else "command")))
        if expect is not None and result.code != expect:
            detail = safe_detail(result, self.workdir)
            raise MatrixError(
                "git %s exited %d (expected %d)%s"
                % (
                    args[0] if args else "command",
                    result.code,
                    expect,
                    (": " + detail) if detail else "",
                )
            )
        return result

    def git_text(self, args, cwd, env=None):
        return self.git(args, cwd, env).stdout.strip()

    def cli(self, args, cwd, env=None, expect=0, label=None):
        cmd_label = label or ("promptpacket " + (args[0] if args else "command"))
        result = run_process([self.binary] + list(args), cwd, env or self.env, cmd_label)
        if expect is not None and result.code != expect:
            detail = safe_detail(result, self.workdir)
            raise MatrixError(
                "%s exited %d (expected %d)%s"
                % (cmd_label, result.code, expect, (": " + detail) if detail else "")
            )
        return result

    def make_repo(self, name, env=None):
        path = os.path.join(self.workdir, name)
        os.makedirs(path, exist_ok=True)
        env = env or self.env
        self.git(["init", "-q", "-b", "main"], path, env)
        self.git(["config", "user.name", "Synthetic Canary"], path, env)
        self.git(["config", "user.email", "canary@example.invalid"], path, env)
        self.git(["config", "commit.gpgsign", "false"], path, env)
        return path

    def make_bare(self, name, env=None):
        path = os.path.join(self.workdir, name)
        env = env or self.env
        self.git(["init", "--bare", "-q", path], self.workdir, env)
        self.git(["symbolic-ref", "HEAD", "refs/heads/main"], path, env)
        return path

    def add_origin(self, repo, bare, env=None):
        self.git(["remote", "add", "origin", bare.replace("\\", "/")], repo, env or self.env)

    def repo_with_origin(self, name, env=None):
        env = env or self.env
        bare = self.make_bare(name + "-origin.git", env)
        repo = self.make_repo(name, env)
        self.add_origin(repo, bare, env)
        return repo, bare

    def init_repo(self, repo, env, flags):
        label = "promptpacket init (" + os.path.basename(repo) + ")"
        return self.cli(["init"] + list(flags), repo, env, expect=0, label=label)

    def commit_files(self, repo, env, message, files=None, name="synthetic.txt", content="synthetic fake data\n"):
        if files is None:
            files = {name: content}
        for relative, data in files.items():
            path = os.path.join(repo, relative)
            parent = os.path.dirname(path)
            if parent:
                os.makedirs(parent, exist_ok=True)
            mode = "wb" if isinstance(data, bytes) else "w"
            if isinstance(data, bytes):
                with open(path, "wb") as handle:
                    handle.write(data)
            else:
                with open(path, "w", encoding="utf-8", newline="\n") as handle:
                    handle.write(data)
        self.git(["add", "-A"], repo, env)
        result = run_process(["git", "commit", "-q", "-m", message], repo, env, "git commit")
        if result.code != 0:
            raise MatrixError("synthetic commit exited %d" % result.code)
        sha = self.git_text(["rev-parse", "HEAD"], repo, env)
        return result, sha

    def notes_show(self, repo, sha, env, expect=0):
        return self.cli_notes(["show", sha], repo, env, expect=expect)

    def cli_notes(self, args, repo, env, expect=0):
        return self.git(["notes", "--ref", GIT_NOTE_REF] + list(args), repo, env, expect=expect)

    def common_dir(self, repo, env):
        raw = self.git_text(["rev-parse", "--git-common-dir"], repo, env)
        if not os.path.isabs(raw):
            raw = os.path.join(repo, raw)
        return os.path.abspath(raw)

    def write_pending(self, repo, env, entries):
        path = os.path.join(self.common_dir(repo, env), "promptpacket", "pending.json")
        os.makedirs(os.path.dirname(path), exist_ok=True)
        body = json.dumps({"entries": entries}, ensure_ascii=False, separators=(",", ":")) + "\n"
        with open(path, "w", encoding="utf-8", newline="\n") as handle:
            handle.write(body)
        return path

    def read_pending(self, repo, env):
        path = os.path.join(self.common_dir(repo, env), "promptpacket", "pending.json")
        check(os.path.isfile(path), "pending spool missing after capture")
        with open(path, "r", encoding="utf-8") as handle:
            raw = handle.read()
        data = parse_json(raw, "pending spool")
        entries = data.get("entries") if isinstance(data, dict) else None
        check(isinstance(entries, list) and entries, "pending spool has no entries")
        return entries, raw

    def fixture_path(self, relative):
        return os.path.join(self.fixtures, relative.replace("/", os.sep))

    def fixture_bytes(self, relative):
        with open(self.fixture_path(relative), "rb") as handle:
            return handle.read()

    def fixture_text(self, relative):
        return self.fixture_bytes(relative).decode("utf-8")

    def build_capture_fixtures(self, repo, env, outdir):
        builder = self.fixture_path("capture/build_capture_fixtures.py")
        result = run_process(
            [self.python, builder, "--out", outdir, "--repo-root", repo],
            self.workdir,
            env,
            "capture fixture builder",
        )
        check(result.code == 0, "capture fixture builder exited %d" % result.code)
        return outdir

    def remote_snapshot(self, repo, env):
        result = self.git(["ls-remote", "origin"], repo, env, label="git ls-remote")
        return result.stdout.strip()

    def remote_ref_exists(self, bare, ref, env):
        result = self.git(["--git-dir", bare, "rev-parse", "--verify", "--quiet", ref], self.workdir, env, expect=None)
        return result.code == 0

    def remote_rev(self, bare, ref, env):
        return self.git_text(["--git-dir", bare, "rev-parse", ref], self.workdir, env)

    def remote_notes_show(self, bare, commit, env, expect=0):
        return self.git(
            ["--git-dir", bare, "notes", "--ref", GIT_NOTE_REF, "show", commit],
            self.workdir,
            env,
            expect=expect,
        )

    def is_ancestor(self, bare, ancestor, descendant, env):
        result = self.git(
            ["--git-dir", bare, "merge-base", "--is-ancestor", ancestor, descendant],
            self.workdir,
            env,
            expect=None,
        )
        return result.code == 0

    def attach_note(self, repo, env, sha, fixture_relative):
        infile = self.workdir + "-note-source.json" if False else os.path.join(self.workdir, "fixture-note.json")
        with open(infile, "wb") as handle:
            handle.write(self.fixture_bytes(fixture_relative))
        self.cli_notes(["add", "-F", infile, sha], repo, env)


def pending_entry(
    entry_id,
    source,
    session_id,
    prompt,
    origin="human",
    parent_id=None,
    timestamp=None,
    sequence=1,
):
    conversation = {"source": source, "id": session_id}
    if parent_id:
        conversation["parentId"] = parent_id
    return {
        "schemaVersion": "promptpacket-log/0.2",
        "entryId": entry_id,
        "conversation": conversation,
        "sequence": sequence,
        "timestamp": timestamp or recent_timestamp(),
        "prompt": prompt,
        "model": {"name": "Synthetic Canary Model", "version": "0.1", "rawId": "synthetic/canary-model"},
        "promptOrigin": origin,
        "timestampBasis": "prompt",
    }


def entry_for(entries, conversation_id=None, origin=None):
    for entry in entries:
        conversation = entry.get("conversation") or {}
        if conversation_id is not None and conversation.get("id") != conversation_id:
            continue
        if origin is not None and entry.get("promptOrigin") != origin:
            continue
        return entry
    return None


def scenario_capture_providers(ctx):
    env = ctx.env

    def setup(name):
        repo = ctx.make_repo(name, env)
        flags = ["--no-review-skill", "--accept-public-repo", os.path.basename(repo)]
        ctx.init_repo(repo, env, flags)
        out = os.path.join(ctx.workdir, name + "-fixtures")
        ctx.build_capture_fixtures(repo, env, out)
        return repo, out

    # OpenCode human session.
    repo, out = setup("capture-opencode")
    oc_env = ctx.with_env(OPENCODE_DB=os.path.join(out, "opencode", "opencode.db"))
    res = ctx.cli(["capture", "--json"], repo, oc_env, label="capture opencode")
    report = parse_json(res.stdout, "capture opencode")
    check(report.get("capturedEntries") == 1, "capture opencode captured entry count mismatch")
    check_absent(
        res.stdout + res.stderr,
        "capture opencode output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("raw synthetic provider token", FAKE_PROVIDER_TOKEN),
            ("human synthetic prompt marker", OPENCODE_MARKER),
            ("orchestrator synthetic prompt marker", OPENCODE_ORCH_MARKER),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )
    entries, raw = ctx.read_pending(repo, env)
    check(len(entries) == 1, "capture opencode pending spool entry count mismatch")
    entry = entry_for(entries, conversation_id="ses_canary_capture", origin="human")
    check(entry is not None, "capture opencode missing human session entry")
    check(entry["conversation"].get("source") == "opencode", "capture opencode conversation source mismatch")
    check_contains(
        entry.get("prompt", ""),
        "capture opencode pending prompt",
        [
            ("human synthetic marker", OPENCODE_MARKER),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_absent(
        entry.get("prompt", ""),
        "capture opencode pending prompt",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )
    check_absent(
        raw,
        "capture opencode pending spool",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("raw synthetic provider token", FAKE_PROVIDER_TOKEN),
        ],
    )

    # Copilot CLI session store plus events reasoning tails.
    repo, out = setup("capture-copilot-cli")
    ctx.git(
        ["config", "--local", "--add", "promptpacket.copilotcliUserDataDir", os.path.join(out, "copilot-cli")],
        repo,
        env,
    )
    res = ctx.cli(["capture", "--json"], repo, env, label="capture copilot cli")
    report = parse_json(res.stdout, "capture copilot cli")
    check(report.get("capturedEntries") == 2, "capture copilot cli captured entry count mismatch")
    check_absent(
        res.stdout + res.stderr,
        "capture copilot cli output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("human synthetic prompt marker", COPILOT_MARKER),
            ("second synthetic prompt marker", COPILOT_SECOND_MARKER),
            ("synthetic reasoning marker", COPILOT_REASONING_MARKER),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )
    entries, raw = ctx.read_pending(repo, env)
    check(len(entries) == 2, "capture copilot cli pending spool entry count mismatch")
    prompts = "\n".join(str(e.get("prompt", "")) for e in entries)
    tails = "\n".join(str(e.get("reasoningTail", "")) for e in entries)
    for entry in entries:
        check(
            (entry.get("conversation") or {}).get("source") == "copilot"
            and (entry.get("conversation") or {}).get("id") == "canary-copilot-session",
            "capture copilot cli conversation identity mismatch",
        )
    check_contains(
        prompts,
        "capture copilot cli pending prompts",
        [
            ("first synthetic prompt marker", COPILOT_MARKER),
            ("second synthetic prompt marker", COPILOT_SECOND_MARKER),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_absent(
        prompts,
        "capture copilot cli pending prompts",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )
    check_contains(
        tails,
        "capture copilot cli pending reasoning tails",
        [
            ("first synthetic reasoning marker", COPILOT_REASONING_MARKER),
            ("second synthetic reasoning marker", COPILOT_REASONING_SECOND_MARKER),
        ],
    )
    check_absent(
        raw,
        "capture copilot cli pending spool",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )

    # Claude Code JSONL transcript.
    repo, out = setup("capture-claude-code")
    ctx.git(
        ["config", "--local", "--add", "promptpacket.claudecodeUserDataDir", os.path.join(out, "claudecode")],
        repo,
        env,
    )
    res = ctx.cli(["capture", "--json"], repo, env, label="capture claude code")
    report = parse_json(res.stdout, "capture claude code")
    check(report.get("capturedEntries") == 1, "capture claude code captured entry count mismatch")
    check_absent(
        res.stdout + res.stderr,
        "capture claude code output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("human synthetic prompt marker", CLAUDECODE_MARKER),
            ("synthetic reasoning marker", CLAUDECODE_REASONING_MARKER),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )
    entries, raw = ctx.read_pending(repo, env)
    check(len(entries) == 1, "capture claude code pending spool entry count mismatch")
    entry = entries[0]
    check(
        (entry.get("conversation") or {}).get("source") == "claudecode"
        and (entry.get("conversation") or {}).get("id") == "ses_canary_claude_001",
        "capture claude code conversation identity mismatch",
    )
    check_contains(
        entry.get("prompt", ""),
        "capture claude code pending prompt",
        [
            ("human synthetic marker", CLAUDECODE_MARKER),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_absent(
        entry.get("prompt", ""),
        "capture claude code pending prompt",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )
    check_contains(
        entry.get("reasoningTail", ""),
        "capture claude code pending reasoning tail",
        [("synthetic reasoning marker", CLAUDECODE_REASONING_MARKER)],
    )
    check_absent(
        raw,
        "capture claude code pending spool",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )

    # Malformed OpenCode database fails safely: exit 0, warning, zero entries, no writes/leaks.
    repo = ctx.make_repo("capture-opencode-malformed", env)
    ctx.init_repo(repo, env, ["--no-review-skill", "--accept-public-repo", os.path.basename(repo)])
    malformed_dir = os.path.join(ctx.workdir, "capture-opencode-malformed-fixtures", "opencode")
    os.makedirs(malformed_dir, exist_ok=True)
    with open(os.path.join(malformed_dir, "opencode.db"), "wb") as handle:
        handle.write(ctx.fixture_bytes("capture/opencode/malformed.txt"))
    mal_env = ctx.with_env(OPENCODE_DB=os.path.join(malformed_dir, "opencode.db"))
    res = ctx.cli(["capture", "--dry-run", "--json"], repo, mal_env, label="capture malformed opencode")
    report = parse_json(res.stdout, "capture malformed opencode")
    check(report.get("capturedEntries") == 0, "capture malformed opencode captured entry count must be 0")
    check(report.get("pendingWritten") is False, "capture malformed opencode must not write pending spool")
    warnings = "\n".join(str(w) for w in (report.get("warnings") or []))
    check_contains(
        warnings,
        "capture malformed opencode warnings",
        [("unreadable/unsupported schema warning", "unreadable or has an unsupported schema")],
    )
    check_absent(
        res.stdout + res.stderr,
        "capture malformed opencode output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("human synthetic prompt marker", OPENCODE_MARKER),
            ("raw malformed database marker", "synthetic-corrupt-opencode-database"),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )

    # Malformed Copilot CLI events warn value-free and omit reasoning tails; store prompts stay redacted.
    repo = ctx.make_repo("capture-copilot-cli-malformed", env)
    ctx.init_repo(repo, env, ["--no-review-skill", "--accept-public-repo", os.path.basename(repo)])
    out = os.path.join(ctx.workdir, "capture-copilot-cli-malformed-fixtures")
    ctx.build_capture_fixtures(repo, env, out)
    malformed_copy = os.path.join(ctx.workdir, "capture-copilot-cli-malformed-events")
    shutil.copytree(os.path.join(out, "copilot-cli"), malformed_copy)
    events_path = os.path.join(
        malformed_copy, "session-state", "canary-copilot-session", "events.jsonl"
    )
    with open(events_path, "wb") as handle:
        handle.write(ctx.fixture_bytes("capture/copilot-cli/malformed-events.jsonl"))
    ctx.git(
        ["config", "--local", "--add", "promptpacket.copilotcliUserDataDir", malformed_copy],
        repo,
        env,
    )
    res = ctx.cli(["capture", "--json"], repo, env, label="capture malformed copilot events")
    report = parse_json(res.stdout, "capture malformed copilot events")
    check(report.get("capturedEntries") == 2, "capture malformed copilot events captured entry count mismatch")
    warnings = "\n".join(str(w) for w in (report.get("warnings") or []))
    check_contains(
        warnings,
        "capture malformed copilot events warnings",
        [("events mismatch reasoning-tail warning", "reasoning tails omitted")],
    )
    check_absent(
        res.stdout + res.stderr,
        "capture malformed copilot events output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("human synthetic prompt marker", COPILOT_MARKER),
            ("second synthetic prompt marker", COPILOT_SECOND_MARKER),
            ("synthetic reasoning marker", COPILOT_REASONING_MARKER),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )
    entries, raw = ctx.read_pending(repo, env)
    check(len(entries) == 2, "capture malformed copilot events pending spool entry count mismatch")
    prompts = "\n".join(str(e.get("prompt", "")) for e in entries)
    tails = "\n".join(str(e.get("reasoningTail", "")) for e in entries)
    check_contains(
        prompts,
        "capture malformed copilot events pending prompts",
        [
            ("first synthetic prompt marker", COPILOT_MARKER),
            ("second synthetic prompt marker", COPILOT_SECOND_MARKER),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_absent(
        prompts,
        "capture malformed copilot events pending prompts",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )
    check_absent(
        tails,
        "capture malformed copilot events pending reasoning tails",
        [("synthetic reasoning marker", COPILOT_REASONING_MARKER)],
    )
    check_absent(
        raw,
        "capture malformed copilot events pending spool",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )

    # Malformed Claude Code JSONL fails loud value-free and captures nothing.
    repo = ctx.make_repo("capture-claude-code-malformed", env)
    ctx.init_repo(repo, env, ["--no-review-skill", "--accept-public-repo", os.path.basename(repo)])
    out = os.path.join(ctx.workdir, "capture-claude-code-malformed-fixtures")
    ctx.build_capture_fixtures(repo, env, out)
    ctx.git(
        [
            "config",
            "--local",
            "--add",
            "promptpacket.claudecodeUserDataDir",
            os.path.join(out, "claudecode-malformed"),
        ],
        repo,
        env,
    )
    res = ctx.cli(["capture", "--dry-run", "--json"], repo, env, label="capture malformed claude code")
    report = parse_json(res.stdout, "capture malformed claude code")
    check(report.get("capturedEntries") == 0, "capture malformed claude code captured entry count must be 0")
    check(report.get("pendingWritten") is False, "capture malformed claude code must not write pending spool")
    warnings = "\n".join(str(w) for w in (report.get("warnings") or []))
    check_contains(
        warnings,
        "capture malformed claude code warnings",
        [("malformed transcript warning", "malformed transcript record")],
    )
    check_absent(
        res.stdout + res.stderr,
        "capture malformed claude code output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("malformed prompt marker", CLAUDECODE_MALFORMED_MARKER),
            ("human synthetic prompt marker", CLAUDECODE_MARKER),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )


def scenario_orchestrator_capture(ctx):
    env = ctx.env

    def setup(name):
        repo = ctx.make_repo(name, env)
        ctx.init_repo(repo, env, ["--no-review-skill", "--accept-public-repo", os.path.basename(repo)])
        out = os.path.join(ctx.workdir, name + "-fixtures")
        ctx.build_capture_fixtures(repo, env, out)
        return repo, out

    # Default off: direct-child orchestrator fixture is not captured; human is.
    repo, out = setup("orchestrator-default-off")
    oc_env = ctx.with_env(OPENCODE_DB=os.path.join(out, "opencode", "opencode.db"))
    res = ctx.cli(["capture", "--json"], repo, oc_env, label="capture orchestrator default off")
    report = parse_json(res.stdout, "capture orchestrator default off")
    check(report.get("capturedEntries") == 1, "capture orchestrator default off captured entry count mismatch")
    check_absent(
        res.stdout + res.stderr,
        "capture orchestrator default off output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("raw synthetic provider token", FAKE_PROVIDER_TOKEN),
            ("orchestrator synthetic prompt marker", OPENCODE_ORCH_MARKER),
            ("human synthetic prompt marker", OPENCODE_MARKER),
        ],
    )
    entries, _ = ctx.read_pending(repo, env)
    check(len(entries) == 1, "capture orchestrator default off pending entry count mismatch")
    check_contains(
        entries[0].get("prompt", ""),
        "capture orchestrator default off pending prompt",
        [
            ("human synthetic marker", OPENCODE_MARKER),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_absent(
        "\n".join(json.dumps(e) for e in entries),
        "capture orchestrator default off pending spool",
        [
            ("orchestrator synthetic prompt marker", OPENCODE_ORCH_MARKER),
            ("child session id", "ses_canary_orch_child"),
        ],
    )

    # Default hook/transport exclusion: an orchestrator pending entry is dropped with a
    # count/source-id warning (no prompt text) and never enters the note.
    human_prompt = "%s synthetic fake human prompt with fake key %s" % (OPENCODE_MARKER, FAKE_PROVIDER_KEY)
    orch_prompt = "%s synthetic fake orchestrator prompt (never real data)" % OPENCODE_ORCH_MARKER
    ctx.write_pending(
        repo,
        env,
        [
            pending_entry("default-human", "opencode", "ses_canary_capture", human_prompt),
            pending_entry(
                "default-child",
                "opencode",
                "ses_canary_orch_child",
                orch_prompt,
                origin="orchestrator",
                parent_id="ses_canary_capture",
            ),
        ],
    )
    commit_res, sha = ctx.commit_files(
        repo, env, "synthetic default orchestrator exclusion commit", name="hook-default.txt"
    )
    check(commit_res.code == 0, "default orchestrator exclusion commit failed")
    check_contains(
        commit_res.stderr,
        "default orchestrator exclusion warnings",
        [
            ("orchestrator exclusion count", "1 pending entries with promptOrigin orchestrator were not attached"),
            ("orchestrator source/id label", "opencode/ses_canary_orch_child"),
            ("transport redaction placeholder count", "api-key=1"),
        ],
    )
    check_absent(
        commit_res.stderr,
        "default orchestrator exclusion warnings",
        [
            ("orchestrator synthetic prompt marker", OPENCODE_ORCH_MARKER),
            ("human synthetic prompt marker", OPENCODE_MARKER),
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
        ],
    )
    note = ctx.notes_show(repo, sha, env).stdout
    check_contains(
        note,
        "default orchestrator exclusion note",
        [
            ("human synthetic marker", OPENCODE_MARKER),
            ("redacted api-key placeholder", REDACTED_API_KEY),
            ("human promptOrigin", '"promptOrigin":"human"'),
        ],
    )
    check_absent(
        note,
        "default orchestrator exclusion note",
        [
            ("orchestrator synthetic prompt marker", OPENCODE_ORCH_MARKER),
            ("orchestrator promptOrigin", '"promptOrigin":"orchestrator"'),
            ("child session id", "ses_canary_orch_child"),
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
        ],
    )

    # Committed opt-in fixture: setting + matching direct-child rule captures both entries.
    repo, out = setup("orchestrator-opt-in")
    config_bytes = ctx.fixture_bytes("config/orchestrator-opt-in.promptpacket.json")
    with open(os.path.join(repo, ".promptpacket.json"), "wb") as handle:
        handle.write(config_bytes)
    ctx.init_repo(
        repo,
        env,
        ["--no-review-skill", "--accept-public-repo", os.path.basename(repo)],
    )
    oc_env = ctx.with_env(OPENCODE_DB=os.path.join(out, "opencode", "opencode.db"))
    res = ctx.cli(["capture", "--json"], repo, oc_env, label="capture orchestrator opt-in")
    report = parse_json(res.stdout, "capture orchestrator opt-in")
    check(report.get("capturedEntries") == 2, "capture orchestrator opt-in captured entry count mismatch")
    check_absent(
        res.stdout + res.stderr,
        "capture orchestrator opt-in output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("raw synthetic provider token", FAKE_PROVIDER_TOKEN),
            ("human synthetic prompt marker", OPENCODE_MARKER),
            ("orchestrator synthetic prompt marker", OPENCODE_ORCH_MARKER),
        ],
    )
    entries, raw = ctx.read_pending(repo, env)
    check(len(entries) == 2, "capture orchestrator opt-in pending spool entry count mismatch")
    human = entry_for(entries, conversation_id="ses_canary_capture", origin="human")
    child = entry_for(entries, conversation_id="ses_canary_orch_child", origin="orchestrator")
    check(human is not None, "capture orchestrator opt-in missing human entry")
    check(child is not None, "capture orchestrator opt-in missing orchestrator entry")
    check(
        human["conversation"].get("parentId") in (None, ""),
        "capture orchestrator opt-in human entry unexpectedly has a parentId",
    )
    check(
        child["conversation"].get("parentId") == "ses_canary_capture",
        "capture orchestrator opt-in child parentId mismatch",
    )
    check_contains(
        human.get("prompt", ""),
        "capture orchestrator opt-in human prompt",
        [
            ("human synthetic marker", OPENCODE_MARKER),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_contains(
        child.get("prompt", ""),
        "capture orchestrator opt-in orchestrator prompt",
        [
            ("orchestrator synthetic marker", OPENCODE_ORCH_MARKER),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_absent(
        raw,
        "capture orchestrator opt-in pending spool",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("raw synthetic provider token", FAKE_PROVIDER_TOKEN),
        ],
    )

    # Hooks attach the opt-in entries and review-table labels Origin orchestrator/human.
    _, sha = ctx.commit_files(
        repo, env, "synthetic orchestrator opt-in commit", files={".promptpacket.json": config_bytes, "hook.txt": "synthetic\n"}
    )
    note = ctx.notes_show(repo, sha, env).stdout
    check_contains(
        note,
        "orchestrator opt-in note",
        [
            ("human synthetic marker", OPENCODE_MARKER),
            ("orchestrator synthetic marker", OPENCODE_ORCH_MARKER),
            ("orchestrator promptOrigin", '"promptOrigin":"orchestrator"'),
            ("child parentId", '"parentId":"ses_canary_capture"'),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_absent(
        note,
        "orchestrator opt-in note",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("raw synthetic provider token", FAKE_PROVIDER_TOKEN),
        ],
    )
    list_res = ctx.cli(
        ["review-table", "--view", "list", "--table-only", "HEAD"], repo, env, label="review-table orchestrator list"
    )
    check_contains(
        list_res.stdout,
        "orchestrator opt-in list view",
        [
            ("list section heading", "## Prompt/model list"),
            ("human Origin label", "**Origin:** human"),
            ("orchestrator Origin label", "**Origin:** orchestrator"),
            ("prompt label", "**Prompt (redacted, quoted data):**"),
            ("entry separator", "\n---\n"),
        ],
    )
    table_res = ctx.cli(
        ["review-table", "--table-only", "HEAD"], repo, env, label="review-table orchestrator table"
    )
    check_contains(
        table_res.stdout,
        "orchestrator opt-in table view",
        [
            ("Origin table column header", "| Origin |"),
            ("prompt table column header", "Prompt (redacted, quoted data)"),
            ("human table row", "| human |"),
            ("orchestrator table row", "| orchestrator |"),
        ],
    )

    # Local per-clone exact-session rule path (setting true + local git config rule, no committed rules).
    repo, out = setup("orchestrator-local-rule")
    with open(os.path.join(repo, ".promptpacket.json"), "w", encoding="utf-8", newline="\n") as handle:
        handle.write(
            json.dumps(
                {"reviewSkill": False, "settings": {"orchestratorPromptCapture": True}},
                indent=2,
            )
            + "\n"
        )
    ctx.init_repo(repo, env, ["--no-review-skill", "--accept-public-repo", os.path.basename(repo)])
    ctx.git(
        ["config", "--local", "--add", "promptpacket.captureOrchestratorSession", "opencode/ses_canary_orch_child"],
        repo,
        env,
    )
    oc_env = ctx.with_env(OPENCODE_DB=os.path.join(out, "opencode", "opencode.db"))
    res = ctx.cli(["capture", "--json"], repo, oc_env, label="capture orchestrator local rule")
    report = parse_json(res.stdout, "capture orchestrator local rule")
    check(report.get("capturedEntries") == 2, "capture orchestrator local rule captured entry count mismatch")
    entries, raw = ctx.read_pending(repo, env)
    check(len(entries) == 2, "capture orchestrator local rule pending spool entry count mismatch")
    child = entry_for(entries, conversation_id="ses_canary_orch_child", origin="orchestrator")
    human = entry_for(entries, conversation_id="ses_canary_capture", origin="human")
    check(child is not None and human is not None, "capture orchestrator local rule missing human/orchestrator entries")
    check(
        child["conversation"].get("parentId") == "ses_canary_capture",
        "capture orchestrator local rule child parentId mismatch",
    )
    check_contains(
        child.get("prompt", ""),
        "capture orchestrator local rule orchestrator prompt",
        [("orchestrator synthetic marker", OPENCODE_ORCH_MARKER), ("redacted api-key placeholder", REDACTED_API_KEY)],
    )
    check_absent(
        raw,
        "capture orchestrator local rule pending spool",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("raw synthetic provider token", FAKE_PROVIDER_TOKEN),
        ],
    )


def scenario_hooks_and_publication(ctx):
    env = ctx.env

    # Installed hooks attach a redacted note to a normal synthetic commit.
    repo, bare = ctx.repo_with_origin("hooks-repo")
    ctx.init_repo(repo, env, ["--no-review-skill", "--accept-public-repo", os.path.basename(repo)])
    _, base = ctx.commit_files(repo, env, "synthetic base commit", name="base.txt")
    ctx.git(["push", "-q", "origin", "main"], repo, env)
    prompt = "%s synthetic fake prompt with fake key %s" % (FEATURE_HUMAN, FAKE_PROVIDER_KEY)
    ctx.write_pending(
        repo,
        env,
        [pending_entry("feature-human", "opencode", "ses_feature_human", prompt)],
    )
    commit_res, sha = ctx.commit_files(repo, env, "synthetic hooked commit", name="hooked.txt")
    check_absent(
        commit_res.stdout + commit_res.stderr,
        "hook commit output",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY), ("human synthetic prompt marker", FEATURE_HUMAN)],
    )
    note = ctx.notes_show(repo, sha, env).stdout
    check_contains(
        note,
        "hooked commit note",
        [
            ("human synthetic marker", FEATURE_HUMAN),
            ("redacted api-key placeholder", REDACTED_API_KEY),
        ],
    )
    check_absent(
        note,
        "hooked commit note",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )
    message = ctx.git_text(["log", "-1", "--format=%B"], repo, env)
    check_contains(
        message,
        "hooked commit trailers",
        [
            ("log schema trailer", "PromptPacket-Log: promptpacket-log/0.2"),
            ("count trailer", "PromptPacket-Count: 1"),
            ("hash trailer", "PromptPacket-Hash: sha256:"),
        ],
    )

    # git push --dry-run writes no remote refs (including notes ref).
    before = ctx.remote_snapshot(repo, env)
    dry = ctx.git(["push", "--dry-run", "origin", "main"], repo, env, expect=None)
    check(dry.code == 0, "git push --dry-run exited %d (expected 0)" % dry.code)
    after = ctx.remote_snapshot(repo, env)
    check(before == after, "git push --dry-run changed remote refs")
    check(
        not ctx.remote_ref_exists(bare, GIT_NOTE_REF, env),
        "git push --dry-run wrote the remote notes ref",
    )

    # Rejected non-fast-forward push leaves every remote ref unchanged (no note side effect).
    writer = os.path.join(ctx.workdir, "remote-writer")
    clone_res = ctx.git(["clone", "-q", bare.replace("\\", "/"), writer], ctx.workdir, env)
    check(clone_res.code == 0, "cloning remote writer repo failed")
    ctx.git(["config", "user.name", "Synthetic Writer"], writer, env)
    ctx.git(["config", "user.email", "writer@example.invalid"], writer, env)
    ctx.git(["config", "commit.gpgsign", "false"], writer, env)
    _, writer_sha = ctx.commit_files(writer, env, "synthetic remote-ahead commit", name="remote.txt")
    ctx.git(["push", "-q", "origin", "main"], writer, env)
    snapshot_before = ctx.remote_snapshot(repo, env)
    rejected = ctx.git(["push", "origin", "main"], repo, env, expect=None)
    check(rejected.code != 0, "diverged push unexpectedly succeeded")
    snapshot_after = ctx.remote_snapshot(repo, env)
    check(snapshot_before == snapshot_after, "rejected push changed remote refs")
    check(
        not ctx.remote_ref_exists(bare, GIT_NOTE_REF, env),
        "rejected push wrote the remote notes ref",
    )
    check(
        ctx.remote_rev(bare, "refs/heads/main", env) == writer_sha,
        "rejected push changed the remote main ref",
    )

    # publish preview writes nothing to remote refs and is value-free.
    local_notes_before = ctx.git_text(["rev-parse", GIT_NOTE_REF], repo, env)
    preview_before = ctx.remote_snapshot(repo, env)
    preview = ctx.cli(["publish", "--json"], repo, env, label="publish preview")
    preview_report = parse_json(preview.stdout, "publish preview")
    check(preview_report.get("dryRun") is True, "publish preview dryRun flag mismatch")
    check(preview_report.get("pushed") is False, "publish preview pushed flag mismatch")
    check(preview_report.get("ok") is True, "publish preview ok flag mismatch")
    preview_after = ctx.remote_snapshot(repo, env)
    check(preview_before == preview_after, "publish preview changed remote refs")
    check(
        ctx.git_text(["rev-parse", GIT_NOTE_REF], repo, env) == local_notes_before,
        "publish preview changed the local notes ref",
    )
    check_absent(
        preview.stdout + preview.stderr,
        "publish preview output",
        [
            ("bare remote path", bare.replace("\\", "/")),
            ("bare remote path", bare),
            ("file URL", "file://"),
            ("human synthetic prompt marker", FEATURE_HUMAN),
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
        ],
    )

    # Two-author publish --push: reconcile union, non-force, bounded attempts, status.
    bare = ctx.make_bare("publish-origin.git", env)
    repo_a = ctx.make_repo("publish-author-a", env)
    ctx.add_origin(repo_a, bare, env)
    ctx.init_repo(repo_a, env, ["--no-review-skill", "--accept-public-repo", os.path.basename(repo_a)])
    _, base_a = ctx.commit_files(repo_a, env, "synthetic publish base", name="base.txt")
    ctx.git(["push", "-q", "origin", "main"], repo_a, env)

    repo_b = os.path.join(ctx.workdir, "publish-author-b")
    clone_b = ctx.git(["clone", "-q", bare.replace("\\", "/"), repo_b], ctx.workdir, env)
    check(clone_b.code == 0, "cloning publish author B failed")
    ctx.git(["config", "user.name", "Synthetic Author B"], repo_b, env)
    ctx.git(["config", "user.email", "authorb@example.invalid"], repo_b, env)
    ctx.git(["config", "commit.gpgsign", "false"], repo_b, env)
    ctx.init_repo(repo_b, env, ["--no-review-skill", "--accept-public-repo", os.path.basename(repo_b)])

    prompt_a = "%s synthetic fake prompt with fake key %s" % (FEATURE_AUTHOR_A, FAKE_PROVIDER_KEY)
    ctx.write_pending(repo_a, env, [pending_entry("author-a", "opencode", "ses_author_a", prompt_a)])
    _, commit_a = ctx.commit_files(repo_a, env, "synthetic author A commit", name="a.txt")
    note_a_local = ctx.notes_show(repo_a, commit_a, env).stdout
    check_contains(
        note_a_local,
        "author A local note",
        [("author A marker", FEATURE_AUTHOR_A), ("redacted api-key placeholder", REDACTED_API_KEY)],
    )

    pub_a = ctx.cli(["publish", "--push", "--remote", "origin", "--json"], repo_a, env, label="publish --push author A")
    rep_a = parse_json(pub_a.stdout, "publish --push author A")
    check(rep_a.get("status") == "published", "publish --push author A status mismatch")
    check(rep_a.get("publicationStatus") == "synced", "publish --push author A publicationStatus mismatch")
    check(rep_a.get("synced") is True and rep_a.get("pushed") is True, "publish --push author A synced/pushed mismatch")
    check(rep_a.get("dryRun") is False, "publish --push author A dryRun mismatch")
    attempts_a = rep_a.get("pushAttempts")
    check(isinstance(attempts_a, int) and 1 <= attempts_a <= 3, "publish --push author A pushAttempts outside bounded range")
    remote_notes_before_b = ctx.remote_rev(bare, GIT_NOTE_REF, env)
    check(remote_notes_before_b != "", "publish --push author A did not publish the remote notes ref")

    prompt_b = "%s synthetic fake prompt with fake key %s" % (FEATURE_AUTHOR_B, FAKE_PROVIDER_KEY)
    ctx.write_pending(repo_b, env, [pending_entry("author-b", "opencode", "ses_author_b", prompt_b)])
    _, commit_b = ctx.commit_files(repo_b, env, "synthetic author B commit", name="b.txt")
    note_b_local = ctx.notes_show(repo_b, commit_b, env).stdout
    check_contains(
        note_b_local,
        "author B local note",
        [("author B marker", FEATURE_AUTHOR_B), ("redacted api-key placeholder", REDACTED_API_KEY)],
    )
    local_b_notes = ctx.git_text(["rev-parse", GIT_NOTE_REF], repo_b, env)
    check(local_b_notes != remote_notes_before_b, "author B local notes history did not diverge")

    # Diverged preview shows pending/reconcile status without writing remote refs.
    diverged_before = ctx.remote_snapshot(repo_b, env)
    preview_b = ctx.cli(["publish", "--json"], repo_b, env, label="publish preview author B")
    rep_prev_b = parse_json(preview_b.stdout, "publish preview author B")
    check(rep_prev_b.get("dryRun") is True and rep_prev_b.get("pushed") is False, "author B preview mode mismatch")
    check(rep_prev_b.get("status") == "diverged", "author B diverged preview status mismatch")
    check(rep_prev_b.get("publicationStatus") == "pending", "author B diverged preview publicationStatus mismatch")
    check(
        rep_prev_b.get("pending") is True and rep_prev_b.get("reconcile") is True,
        "author B diverged preview pending/reconcile flags mismatch",
    )
    check(
        isinstance(rep_prev_b.get("mergeFromRemoteNoteCount"), int)
        and rep_prev_b.get("mergeFromRemoteNoteCount") >= 1,
        "author B diverged preview mergeFromRemoteNoteCount mismatch",
    )
    check(diverged_before == ctx.remote_snapshot(repo_b, env), "author B diverged preview changed remote refs")

    pub_b = ctx.cli(["publish", "--push", "--json"], repo_b, env, label="publish --push author B")
    rep_b = parse_json(pub_b.stdout, "publish --push author B")
    check(rep_b.get("status") == "published", "publish --push author B status mismatch")
    check(rep_b.get("publicationStatus") == "synced", "publish --push author B publicationStatus mismatch")
    check(rep_b.get("synced") is True and rep_b.get("pushed") is True, "publish --push author B synced/pushed mismatch")
    check(rep_b.get("dryRun") is False, "publish --push author B dryRun mismatch")
    check(rep_b.get("reconcile") is True and rep_b.get("reconciled") is True, "publish --push author B reconcile flags mismatch")
    check(
        isinstance(rep_b.get("mergeFromRemoteNoteCount"), int) and rep_b.get("mergeFromRemoteNoteCount") >= 1,
        "publish --push author B mergeFromRemoteNoteCount mismatch",
    )
    attempts_b = rep_b.get("pushAttempts")
    check(
        isinstance(attempts_b, int) and 1 <= attempts_b <= 3,
        "publish --push author B pushAttempts outside bounded range",
    )
    remote_notes_after_b = ctx.remote_rev(bare, GIT_NOTE_REF, env)
    check(remote_notes_after_b != remote_notes_before_b, "publish --push author B did not advance remote notes ref")
    check(
        rep_b.get("pushedOid") == remote_notes_after_b,
        "publish --push author B pushedOid does not match remote notes head",
    )
    check(
        ctx.is_ancestor(bare, remote_notes_before_b, remote_notes_after_b, env),
        "publish --push author B rewrote remote notes history (old head is not an ancestor)",
    )
    note_a_remote = ctx.remote_notes_show(bare, commit_a, env).stdout
    note_b_remote = ctx.remote_notes_show(bare, commit_b, env).stdout
    check_contains(
        note_a_remote,
        "remote reconciled note for author A",
        [("author A marker", FEATURE_AUTHOR_A), ("redacted api-key placeholder", REDACTED_API_KEY)],
    )
    check_contains(
        note_b_remote,
        "remote reconciled note for author B",
        [("author B marker", FEATURE_AUTHOR_B), ("redacted api-key placeholder", REDACTED_API_KEY)],
    )
    check_absent(
        note_a_remote + note_b_remote,
        "remote reconciled notes",
        [("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )
    check(
        ctx.remote_rev(bare, "refs/heads/main", env) == base_a,
        "publish --push changed the remote branch ref",
    )
    for label, output in (("publish --push author A output", pub_a.stdout + pub_a.stderr), ("publish --push author B output", pub_b.stdout + pub_b.stderr)):
        check_absent(
            output,
            label,
            [
                ("bare remote path", bare.replace("\\", "/")),
                ("bare remote path", bare),
                ("file URL", "file://"),
                ("author A synthetic marker", FEATURE_AUTHOR_A),
                ("author B synthetic marker", FEATURE_AUTHOR_B),
                ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ],
        )


def setting_by_key(report, key):
    for setting in report.get("settings") or []:
        if setting.get("key") == key:
            return setting
    return None


def scenario_config_doctor_uninstall_rules(ctx):
    env = ctx.env

    # Init (no --no-review-skill) installs review + four mining skills across harness roots;
    # pre-existing unrelated hook is preserved/chained; doctor healthy after a hooked commit.
    repo, _bare = ctx.repo_with_origin("skills-repo")
    unrelated_hook = (
        "#!/bin/sh\n"
        "echo unrelated-hook-ran >> \"$(git rev-parse --git-dir)/unrelated-hook.log\"\n"
        "exit 0\n"
    )
    hook_path = os.path.join(repo, ".git", "hooks", "post-commit")
    os.makedirs(os.path.dirname(hook_path), exist_ok=True)
    with open(hook_path, "w", encoding="utf-8", newline="\n") as handle:
        handle.write(unrelated_hook)
    os.chmod(hook_path, 0o755)
    init_res = ctx.init_repo(repo, env, ["--accept-public-repo", os.path.basename(repo)])
    check_absent(
        init_res.stdout + init_res.stderr,
        "skill init output",
        [("crash traceback", "Traceback (most recent call last)")],
    )
    for harness in SKILL_HARNESSES:
        for skill in SKILL_NAMES:
            path = os.path.join(repo, harness.replace("/", os.sep), skill, "SKILL.md")
            check(os.path.isfile(path), "installed skill file missing for %s/%s" % (harness, skill))
            with open(path, "r", encoding="utf-8") as handle:
                content = handle.read()
            check_contains(
                content,
                "installed skill file (%s)" % skill,
                [("managed skill stamp", "<!-- promptpacket-skill: installed by")],
            )
    backup_path = os.path.join(repo, ".git", "hooks", "post-commit.pre-promptpacket")
    check(os.path.isfile(backup_path), "pre-existing unrelated hook backup missing after init")
    with open(backup_path, "r", encoding="utf-8", newline="\n") as handle:
        check(handle.read().replace("\r\n", "\n") == unrelated_hook, "pre-existing hook backup content changed")
    with open(hook_path, "r", encoding="utf-8") as handle:
        managed_post_commit = handle.read()
    check_contains(
        managed_post_commit,
        "managed post-commit hook",
        [("chain reference to preserved unrelated hook backup", ".pre-promptpacket")],
    )

    healthy_prompt = "%s synthetic fake human prompt with fake key %s" % (FEATURE_HUMAN, FAKE_PROVIDER_KEY)
    ctx.write_pending(repo, env, [pending_entry("feature-skills", "opencode", "ses_feature_skills", healthy_prompt)])
    _, healthy_sha = ctx.commit_files(repo, env, "synthetic healthy state commit", name="healthy.txt")
    note = ctx.notes_show(repo, healthy_sha, env).stdout
    check_contains(
        note,
        "healthy state commit note",
        [("human synthetic marker", FEATURE_HUMAN), ("redacted api-key placeholder", REDACTED_API_KEY)],
    )
    check_absent(note, "healthy state commit note", [("raw synthetic provider key", FAKE_PROVIDER_KEY)])
    hook_log = os.path.join(repo, ".git", "unrelated-hook.log")
    check(os.path.isfile(hook_log), "unrelated user hook did not run while chained")
    doctor = ctx.cli(["doctor", "--json"], repo, env, label="doctor healthy")
    doctor_report = parse_json(doctor.stdout, "doctor healthy")
    check(doctor_report.get("status") == "healthy", "doctor healthy status mismatch")
    check(doctor_report.get("exitCode") == 0, "doctor healthy exitCode mismatch")
    for check_item in doctor_report.get("checks") or []:
        check(check_item.get("status") == "ok", "doctor healthy check not ok (%s)" % check_item.get("id"))
    plain_doctor = ctx.cli(["doctor"], repo, env, label="doctor healthy plain")
    check_contains(
        plain_doctor.stdout,
        "doctor healthy plain output",
        [("healthy overall line", "Overall: HEALTHY")],
    )

    # Config reports orchestrator opt-in fixture as repo layer.
    repo_config, _ = ctx.repo_with_origin("config-optin-repo")
    with open(os.path.join(repo_config, ".promptpacket.json"), "wb") as handle:
        handle.write(ctx.fixture_bytes("config/orchestrator-opt-in.promptpacket.json"))
    ctx.init_repo(
        repo_config,
        env,
        ["--no-review-skill", "--accept-public-repo", os.path.basename(repo_config)],
    )
    cfg = ctx.cli(["config", "--json"], repo_config, env, label="config opt-in fixture")
    cfg_report = parse_json(cfg.stdout, "config opt-in fixture")
    orch_setting = setting_by_key(cfg_report, "orchestratorPromptCapture")
    check(orch_setting is not None, "config opt-in fixture missing orchestratorPromptCapture setting")
    check(orch_setting.get("value") is True and orch_setting.get("source") == "repo", "config opt-in fixture setting mismatch")

    # Org policy precedence: local fixture repo/file pointer; policy forces orchestratorPromptCapture off
    # and bounds reasoningTailLength; explicit out-of-policy values fail loud naming the setting.
    policy_bytes = ctx.fixture_bytes("rules/org-policy.json")
    policy_repo = ctx.make_repo("org-policy-fixture-repo", env)
    policy_rel = "rules/org-policy.json"
    policy_path = os.path.join(policy_repo, "rules", "org-policy.json")
    os.makedirs(os.path.dirname(policy_path), exist_ok=True)
    with open(policy_path, "wb") as handle:
        handle.write(policy_bytes)
    ctx.git(["add", "rules/org-policy.json"], policy_repo, env)
    ctx.git(["commit", "-q", "-m", "synthetic org policy fixture"], policy_repo, env)
    policy_commit = ctx.git_text(["rev-parse", "HEAD"], policy_repo, env)
    policy_sha = "sha256:" + hashlib.sha256(policy_bytes).hexdigest()
    policy_source = os.path.abspath(policy_repo)
    try:
        from pathlib import Path
        policy_source = Path(policy_repo).resolve().as_uri()
    except Exception:
        policy_source = os.path.abspath(policy_repo).replace("\\", "/")
    pointer = {
        "source": policy_source,
        "path": policy_rel,
        "commit": policy_commit,
        "sha256": policy_sha,
    }

    repo_policy, _ = ctx.repo_with_origin("org-policy-repo")
    policy_config = {
        "reviewSkill": False,
        "settings": {"reasoningTailLength": 500},
        "orgPolicy": pointer,
    }
    with open(os.path.join(repo_policy, ".promptpacket.json"), "w", encoding="utf-8", newline="\n") as handle:
        handle.write(json.dumps(policy_config, indent=2) + "\n")
    policy_init = ctx.cli(
        ["init", "--no-review-skill", "--accept-public-repo", os.path.basename(repo_policy)],
        repo_policy,
        env,
        label="init org policy",
    )
    check_absent(
        policy_init.stdout + policy_init.stderr,
        "init org policy output",
        [("policy-not-in-force banner", "ORG POLICY IS NOT IN FORCE")],
    )
    cache_dir = os.path.join(ctx.common_dir(repo_policy, env), "promptpacket")
    for name in ("org-policy.json", "org-policy.meta.json"):
        check(os.path.isfile(os.path.join(cache_dir, name)), "org policy cache file missing after init")
    with open(os.path.join(cache_dir, "org-policy.json"), "rb") as handle:
        check(handle.read() == policy_bytes, "org policy cache bytes mismatch")

    cfg_policy = ctx.cli(["config", "--json"], repo_policy, env, label="config org policy")
    rep_policy = parse_json(cfg_policy.stdout, "config org policy")
    org_policy = rep_policy.get("orgPolicy") or {}
    check(org_policy.get("configured") is True and org_policy.get("inForce") is True, "org policy not in force in config")
    orch_locked = setting_by_key(rep_policy, "orchestratorPromptCapture")
    check(orch_locked is not None, "config org policy missing orchestratorPromptCapture")
    check(orch_locked.get("value") is False, "org policy did not force orchestratorPromptCapture off")
    check(orch_locked.get("policyLocked") is True, "org policy did not lock orchestratorPromptCapture")
    check(
        "locked to false" in str(orch_locked.get("policyConstraint", "")),
        "org policy orchestratorPromptCapture constraint wording missing",
    )
    tail_setting = setting_by_key(rep_policy, "reasoningTailLength")
    check(tail_setting is not None, "config org policy missing reasoningTailLength")
    check(
        tail_setting.get("value") == 500 and tail_setting.get("source") == "repo",
        "in-bound repo reasoningTailLength did not apply with repo source",
    )
    check(
        "within org policy bounds" in str(tail_setting.get("policyConstraint", "")),
        "in-bound reasoningTailLength policy constraint wording missing",
    )
    bounds = tail_setting.get("policyBounds") or {}
    check(bounds.get("min") == 180 and bounds.get("max") == 2000, "org policy reasoningTailLength bounds mismatch")

    # Explicit repo orchestratorPromptCapture=true under the force-off policy fails loud naming the setting.
    out_of_policy = dict(policy_config)
    out_of_policy["settings"] = {"reasoningTailLength": 500, "orchestratorPromptCapture": True}
    with open(os.path.join(repo_policy, ".promptpacket.json"), "w", encoding="utf-8", newline="\n") as handle:
        handle.write(json.dumps(out_of_policy, indent=2) + "\n")
    cfg_bad = ctx.cli(["config", "--json"], repo_policy, env, expect=None, label="config out-of-policy orchestrator")
    check(cfg_bad.code != 0, "config out-of-policy orchestrator setting unexpectedly succeeded")
    check_contains(
        cfg_bad.stderr,
        "config out-of-policy orchestrator diagnostics",
        [("setting name", "orchestratorPromptCapture"), ("policy refusal", "not allowed by org policy")],
    )
    check_absent(
        cfg_bad.stdout + cfg_bad.stderr,
        "config out-of-policy orchestrator diagnostics",
        [
            ("synthetic prompt marker", FEATURE_HUMAN),
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )
    init_bad = ctx.cli(
        ["init", "--no-review-skill", "--accept-public-repo", os.path.basename(repo_policy)],
        repo_policy,
        env,
        expect=None,
        label="init out-of-policy orchestrator",
    )
    check(init_bad.code != 0, "init out-of-policy orchestrator setting unexpectedly succeeded")
    check_contains(
        init_bad.stderr,
        "init out-of-policy orchestrator diagnostics",
        [("setting name", "orchestratorPromptCapture"), ("policy refusal", "not allowed by org policy")],
    )

    # Explicit repo reasoningTailLength below the policy minimum fails loud naming the setting.
    below = dict(policy_config)
    below["settings"] = {"reasoningTailLength": 100}
    with open(os.path.join(repo_policy, ".promptpacket.json"), "w", encoding="utf-8", newline="\n") as handle:
        handle.write(json.dumps(below, indent=2) + "\n")
    tail_bad = ctx.cli(["config", "--json"], repo_policy, env, expect=None, label="config out-of-policy reasoning tail")
    check(tail_bad.code != 0, "config out-of-policy reasoningTailLength unexpectedly succeeded")
    check_contains(
        tail_bad.stderr,
        "config out-of-policy reasoning tail diagnostics",
        [
            ("setting name", "reasoningTailLength"),
            ("policy minimum wording", "below the org policy minimum"),
            ("policy bound", "180"),
        ],
    )
    check_absent(
        tail_bad.stdout + tail_bad.stderr,
        "config out-of-policy reasoning tail diagnostics",
        [("synthetic prompt marker", FEATURE_HUMAN), ("raw synthetic provider key", FAKE_PROVIDER_KEY)],
    )

    # Machine layer out-of-policy also fails loud naming the setting.
    with open(os.path.join(repo_policy, ".promptpacket.json"), "w", encoding="utf-8", newline="\n") as handle:
        handle.write(json.dumps(policy_config, indent=2) + "\n")
    machine_path = rep_policy.get("machineConfigPath")
    check(isinstance(machine_path, str) and machine_path, "config report missing machineConfigPath")
    os.makedirs(os.path.dirname(machine_path), exist_ok=True)
    with open(machine_path, "w", encoding="utf-8", newline="\n") as handle:
        handle.write(json.dumps({"settings": {"orchestratorPromptCapture": True}}, indent=2) + "\n")
    machine_bad = ctx.cli(["config", "--json"], repo_policy, env, expect=None, label="config out-of-policy machine setting")
    check(machine_bad.code != 0, "config out-of-policy machine setting unexpectedly succeeded")
    check_contains(
        machine_bad.stderr,
        "config out-of-policy machine diagnostics",
        [("setting name", "orchestratorPromptCapture"), ("policy refusal", "not allowed by org policy")],
    )
    # Restore the valid empty machine-layer baseline (rather than leaving an
    # absent machine config file path to vary across OS error mappings).
    with open(machine_path, "w", encoding="utf-8", newline="\n") as handle:
        handle.write('{"settings": {}}\n')
    # Restored in-bound repo config still reports clean after machine file restoration.
    ctx.cli(["config", "--json"], repo_policy, env, label="config org policy restored")

    # Uninstall reverses managed hooks/skills/config while preserving notes and the unrelated hook.
    unmanaged_skill = os.path.join(repo, ".opencode", "skills", "canary-unmanaged-skill", "SKILL.md")
    os.makedirs(os.path.dirname(unmanaged_skill), exist_ok=True)
    with open(unmanaged_skill, "w", encoding="utf-8", newline="\n") as handle:
        handle.write("# User unmanaged skill\n")
    uninstall = ctx.cli(["uninstall", "--json"], repo, env, label="uninstall")
    uninstall_report = parse_json(uninstall.stdout, "uninstall")
    check(uninstall_report.get("ok") is True, "uninstall ok flag mismatch")
    with open(hook_path, "r", encoding="utf-8", newline="\n") as handle:
        restored_hook = handle.read().replace("\r\n", "\n")
    check(restored_hook == unrelated_hook, "uninstall did not restore the unrelated user hook intact")
    check(not os.path.exists(backup_path), "uninstall left the preserved hook backup behind")
    for hook_name in ("commit-msg", "pre-push"):
        managed_path = os.path.join(repo, ".git", "hooks", hook_name)
        check(not os.path.exists(managed_path), "uninstall left managed hook %s" % hook_name)
    for harness in SKILL_HARNESSES:
        for skill in SKILL_NAMES:
            path = os.path.join(repo, harness.replace("/", os.sep), skill, "SKILL.md")
            check(not os.path.exists(path), "uninstall left managed skill file %s/%s" % (harness, skill))
    check(os.path.isfile(unmanaged_skill), "uninstall removed an unmanaged skill file")
    repo_config_path = os.path.join(repo, ".promptpacket.json")
    if os.path.isfile(repo_config_path):
        with open(repo_config_path, "r", encoding="utf-8") as handle:
            remaining = parse_json(handle.read(), "post-uninstall repo config")
        if isinstance(remaining, dict):
            check("reviewSkill" not in remaining, "uninstall left init-managed reviewSkill config")
            check("publicRepoAcknowledgment" not in remaining, "uninstall left init-managed acknowledgment config")
    fetch_refs = ctx.git(["config", "--local", "--get-all", "remote.origin.fetch"], repo, env, expect=None).stdout
    check("refs/notes/promptpacket" not in fetch_refs, "uninstall left managed notes fetch refspec")
    rewrite_ref = ctx.git(["config", "--local", "--get", "notes.rewriteRef"], repo, env, expect=None).stdout
    check("refs/notes/promptpacket" not in rewrite_ref, "uninstall left managed notes rewriteRef")
    preserved_note = ctx.notes_show(repo, healthy_sha, env).stdout
    check_contains(
        preserved_note,
        "preserved note after uninstall",
        [("human synthetic marker", FEATURE_HUMAN), ("redacted api-key placeholder", REDACTED_API_KEY)],
    )
    check_absent(preserved_note, "preserved note after uninstall", [("raw synthetic provider key", FAKE_PROVIDER_KEY)])
    hook_log_before = len(open(hook_log, "r", encoding="utf-8").read().splitlines())
    _, post_uninstall_sha = ctx.commit_files(repo, env, "synthetic post-uninstall commit", name="post-uninstall.txt")
    hook_log_after = len(open(hook_log, "r", encoding="utf-8").read().splitlines())
    check(hook_log_after >= hook_log_before + 1, "restored unrelated hook did not run after uninstall")
    # Post-uninstall commits no longer attach promptpacket notes.
    post_note = ctx.git(
        ["notes", "--ref", GIT_NOTE_REF, "show", post_uninstall_sha],
        repo,
        env,
        expect=None,
    )
    check(post_note.code != 0 or not post_note.stdout.strip(), "post-uninstall commit unexpectedly attached a note")
    doctor_uninstalled = ctx.cli(["doctor", "--json"], repo, env, label="doctor uninstalled")
    doctor_uninstalled_report = parse_json(doctor_uninstalled.stdout, "doctor uninstalled")
    check(
        doctor_uninstalled_report.get("status") == "healthy" and doctor_uninstalled_report.get("exitCode") == 0,
        "doctor did not report healthy uninstalled clean state after uninstall",
    )

    # Rules validation/test surfaces (documented CLI: rules test single-file validates the rules file;
    # there is no separate `rules validate` subcommand).
    rules_dir = os.path.join(ctx.workdir, "rules-check")
    os.makedirs(rules_dir, exist_ok=True)
    valid_rules = ctx.fixture_bytes("rules/repo-rules.json")
    valid_rules_path = os.path.join(rules_dir, "repo-rules.json")
    with open(valid_rules_path, "wb") as handle:
        handle.write(valid_rules)
    samples_path = os.path.join(rules_dir, "rules-samples.txt")
    with open(samples_path, "wb") as handle:
        handle.write(ctx.fixture_bytes("rules/rules-samples.txt"))
    rules_test = ctx.cli(
        ["rules", "test", valid_rules_path, samples_path, "--json"],
        rules_dir,
        env,
        label="rules test samples",
    )
    rules_report = parse_json(rules_test.stdout, "rules test samples")
    check(rules_report.get("samples") == 3 and rules_report.get("rules") == 1, "rules test samples report counts mismatch")
    results = rules_report.get("results") or []
    check(len(results) == 3, "rules test samples results length mismatch")
    check(results[0].get("placeholders", {}).get("token") == 1, "rules test sample 1 did not redact low-entropy token via repo rule")
    check(results[0].get("ruleMatches", {}).get("canary-rule-low-entropy-token") == 1, "rules test sample 1 rule match count mismatch")
    check(results[1].get("placeholders", {}).get("secret") == 1, "rules test sample 2 did not redact built-in secret")
    check(results[2].get("totalPlaceholders") == 0, "rules test sample 3 clean line was redacted")
    check_absent(
        rules_test.stdout + rules_test.stderr,
        "rules test samples output",
        [
            ("low-entropy sample marker", "CANARYRULE_FAKEAAAAAAAA"),
            ("high-entropy sample marker", "CANARYRULE_FAKE1234567890AZ"),
            ("human synthetic prompt marker", FEATURE_HUMAN),
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
        ],
    )

    invalid_rules_path = os.path.join(rules_dir, "invalid-rules.json")
    with open(invalid_rules_path, "w", encoding="utf-8", newline="\n") as handle:
        handle.write(
            json.dumps(
                {
                    "schemaVersion": "promptpacket-rules/0.1",
                    "rules": [
                        {
                            "id": "canary-rule-invalid-everything",
                            "pattern": ".*",
                            "type": "token",
                        }
                    ],
                }
            )
            + "\n"
        )
    invalid_res = ctx.cli(
        ["rules", "test", invalid_rules_path, samples_path],
        rules_dir,
        env,
        expect=None,
        label="rules test invalid",
    )
    check(invalid_res.code == 1, "rules test invalid rules exit code mismatch (expected 1)")
    check_contains(
        invalid_res.stdout + invalid_res.stderr,
        "rules test invalid diagnostics",
        [
            ("rules file invalid banner", "rules file is invalid"),
            ("invalid rule id", "canary-rule-invalid-everything"),
            ("empty-match reason", "empty string"),
        ],
    )
    check_absent(
        invalid_res.stdout + invalid_res.stderr,
        "rules test invalid diagnostics",
        [
            ("rule pattern echoed", ".*"),
            ("low-entropy sample marker", "CANARYRULE_FAKEAAAAAAAA"),
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )

    # Custom corpus gate with repo rules installed as .promptpacket-rules.json.
    corpus_repo = ctx.make_repo("rules-corpus-repo", env)
    with open(os.path.join(corpus_repo, ".promptpacket-rules.json"), "wb") as handle:
        handle.write(valid_rules)
    ctx.git(["add", ".promptpacket-rules.json"], corpus_repo, env)
    ctx.commit_files(corpus_repo, env, "synthetic repo rules fixture", name="rules.txt")
    corpus_dir = os.path.join(ctx.workdir, "corpus")
    os.makedirs(corpus_dir, exist_ok=True)
    pass_path = os.path.join(corpus_dir, "corpus-pass.json")
    fail_path = os.path.join(corpus_dir, "corpus-fail.json")
    with open(pass_path, "wb") as handle:
        handle.write(ctx.fixture_bytes("rules/corpus-pass.json"))
    with open(fail_path, "wb") as handle:
        handle.write(ctx.fixture_bytes("rules/corpus-fail.json"))
    corpus_pass = ctx.cli(
        ["rules", "test", "--corpus", pass_path, "--json"],
        corpus_repo,
        env,
        label="rules corpus pass",
    )
    pass_report = parse_json(corpus_pass.stdout, "rules corpus pass")
    check(pass_report.get("passed") is True, "rules corpus pass passed flag mismatch")
    check_absent(
        corpus_pass.stdout + corpus_pass.stderr,
        "rules corpus pass output",
        [
            ("low-entropy token marker", "CANARYRULE_FAKEAAAAAAAA"),
            ("built-in fake key marker", "sk-CORPUSfakekey000000000000000000000000"),
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
        ],
    )
    check_contains(
        corpus_pass.stdout + corpus_pass.stderr,
        "rules corpus pass output",
        [("rule-only pass category", "canary-rules/low-entropy-token")],
    )
    corpus_fail = ctx.cli(
        ["rules", "test", "--corpus", fail_path],
        corpus_repo,
        env,
        expect=None,
        label="rules corpus fail",
    )
    check(corpus_fail.code == 1, "rules corpus fail exit code mismatch (expected 1)")
    check_contains(
        corpus_fail.stdout + corpus_fail.stderr,
        "rules corpus fail diagnostics",
        [
            ("failing case id", "canary-rules/intentional-fail-case"),
            ("failing case category", "canary-rules/fail-intentional"),
        ],
    )
    check_absent(
        corpus_fail.stdout + corpus_fail.stderr,
        "rules corpus fail diagnostics",
        [
            ("unredacted fail marker", "CANARYRULEMISS_FAKEAAAAAAAA"),
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("crash traceback", "Traceback (most recent call last)"),
        ],
    )


def scenario_review_table_history_skills(ctx):
    env = ctx.env

    def write_empty_repo_config(target):
        with open(os.path.join(target, ".promptpacket.json"), "w", encoding="utf-8", newline="\n") as handle:
            handle.write('{}\n')

    # Review-table list + table views over canonical note fixtures.
    repo = ctx.make_repo("review-fixtures", env)
    write_empty_repo_config(repo)
    _, base = ctx.commit_files(repo, env, "synthetic review base", name="base.txt")
    _, present_sha = ctx.commit_files(repo, env, "synthetic present note commit", name="present.txt")
    ctx.attach_note(repo, env, present_sha, "notes/pr-present.json")
    _, long_sha = ctx.commit_files(repo, env, "synthetic long reasoning note commit", name="long.txt")
    ctx.attach_note(repo, env, long_sha, "notes/long-reasoning.json")
    present_range = base + ".." + present_sha
    long_range = present_sha + ".." + long_sha

    list_res = ctx.cli(
        ["review-table", "--view", "list", present_range],
        repo,
        env,
        label="review-table present list",
    )
    check_contains(
        list_res.stdout,
        "review-table present list view",
        [
            ("list section heading", "## Prompt/model list"),
            ("human Origin label", "**Origin:** human"),
            ("orchestrator Origin label", "**Origin:** orchestrator"),
            ("prompt label", "**Prompt (redacted, quoted data):**"),
            ("multiline <br> rendering", "CANARY-FIXTURE-MULTILINE-HUMAN-LINE-1 synthetic fake line one (never real data)<br>CANARY-FIXTURE-MULTILINE-HUMAN-LINE-2"),
            ("literal <br> escaped as data", "&lt;br&gt;"),
            ("orchestrator synthetic marker", "CANARY-FIXTURE-ORCHESTRATOR"),
            ("entry separator", "\n---\n"),
        ],
    )
    check_absent(
        list_res.stdout,
        "review-table present list view",
        [
            ("literal raw <br> input", "literal <br>"),
            ("raw newline inside prompt value", "line one (never real data)\nCANARY-FIXTURE-MULTILINE-HUMAN-LINE-2"),
        ],
    )
    table_res = ctx.cli(
        ["review-table", "--table-only", present_range],
        repo,
        env,
        label="review-table present table",
    )
    check_contains(
        table_res.stdout,
        "review-table present table view",
        [
            ("table header with conditional Origin column", "| Conversation (short) | Origin | Prompt (redacted, quoted data) | Model |"),
            ("human table row", "| human |"),
            ("orchestrator table row", "| orchestrator |"),
            ("multiline <br> rendering", "CANARY-FIXTURE-MULTILINE-HUMAN-LINE-1 synthetic fake line one (never real data)<br>CANARY-FIXTURE-MULTILINE-HUMAN-LINE-2"),
            ("literal <br> escaped as data", "&lt;br&gt;"),
        ],
    )
    check_absent(
        table_res.stdout,
        "review-table present table view",
        [
            ("literal raw <br> input", "literal <br>"),
            ("raw newline inside table cell", "line one (never real data)\nCANARY-FIXTURE-MULTILINE-HUMAN-LINE-2"),
            ("acceptance criteria section in table-only mode", "## Acceptance criteria"),
            ("findings section in table-only mode", "## Findings"),
            ("verdict section in table-only mode", "## Verdict"),
        ],
    )

    # List view reasoning-tail line for the long-reasoning fixture (default list budget hides START, keeps END).
    long_list_res = ctx.cli(
        ["review-table", "--table-only", "--view", "list", long_range],
        repo,
        env,
        label="review-table long reasoning list",
    )
    check_contains(
        long_list_res.stdout,
        "review-table long reasoning list view",
        [
            ("reasoning tail label", "**Reasoning tail:**"),
            ("end marker kept", LONG_END),
            ("reasoning newline <br> rendering", "<br>"),
        ],
    )
    check_absent(
        long_list_res.stdout,
        "review-table long reasoning list view",
        [("start marker truncated", LONG_START)],
    )

    # Reasoning-tail environment display budgets.
    def review_long(args, overrides, expect=0):
        return ctx.cli(
            ["review-table"] + args + [long_range],
            repo,
            ctx.with_env(env, **overrides),
            expect=expect,
            label="review-table long reasoning display",
        )

    default_table = review_long(["--table-only"], {})
    check_contains(
        default_table.stdout,
        "default table reasoning tail",
        [("end marker kept", LONG_END), ("reasoning newline <br> rendering", "<br>")],
    )
    check_absent(default_table.stdout, "default table reasoning tail", [("start marker truncated", LONG_START)])

    floor_table = review_long(["--table-only"], {"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "300"})
    check_contains(floor_table.stdout, "floor 300 table reasoning tail", [("end marker kept", LONG_END)])
    check_absent(floor_table.stdout, "floor 300 table reasoning tail", [("start marker truncated", LONG_START)])
    check(floor_table.stdout != default_table.stdout, "floor 300 display did not change the table tail")
    check(
        floor_table.stdout.count("Synthetic fake reasoning line") > default_table.stdout.count("Synthetic fake reasoning line"),
        "floor 300 display did not include more reasoning text than default",
    )

    fixed_table = review_long(
        ["--table-only"],
        {"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "300", "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING": "300"},
    )
    check(fixed_table.stdout == floor_table.stdout, "floor==ceiling absolute fixed mode did not match budget 300")
    scale_zero_table = review_long(
        ["--table-only"],
        {"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "300", "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE": "0"},
    )
    check(scale_zero_table.stdout == floor_table.stdout, "scale 0 absolute fixed mode did not match budget 300")

    full_table = review_long(
        ["--table-only"],
        {"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "10000", "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING": "10000"},
    )
    check_contains(
        full_table.stdout,
        "full table reasoning tail",
        [("start marker kept at full budget", LONG_START), ("end marker kept at full budget", LONG_END)],
    )

    # Scaling: larger scale keeps a longer suffix; ceiling caps it.
    scale_100 = review_long(
        ["--table-only"],
        {
            "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "1",
            "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING": "10000",
            "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE": "100",
        },
    )
    scale_50 = review_long(
        ["--table-only"],
        {
            "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "1",
            "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING": "10000",
            "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE": "50",
        },
    )
    scale_25 = review_long(
        ["--table-only"],
        {
            "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "1",
            "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING": "10000",
            "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE": "25",
        },
    )
    check(scale_100.stdout != scale_50.stdout and scale_50.stdout != scale_25.stdout, "scale did not change displayed tail length")
    check(len(scale_100.stdout) > len(scale_50.stdout) > len(scale_25.stdout), "scale did not monotonically change displayed tail")
    check_contains(scale_100.stdout, "scale 100 reasoning tail", [("end marker kept at larger budget", LONG_END)])
    check_absent(scale_50.stdout, "scale 50 reasoning tail", [("end marker outside small budget", LONG_END)])
    check_absent(scale_25.stdout, "scale 25 reasoning tail", [("end marker outside small budget", LONG_END)])
    ceiling_capped = review_long(
        ["--table-only"],
        {
            "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "1",
            "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING": "80",
            "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE": "100",
        },
    )
    check(ceiling_capped.stdout != scale_100.stdout, "ceiling did not cap the scaled table tail")
    check_absent(ceiling_capped.stdout, "ceiling capped reasoning tail", [("start marker truncated", LONG_START)])

    # List view fixed length cases.
    list_default = review_long(["--table-only", "--view", "list"], {})
    list_200 = review_long(
        ["--table-only", "--view", "list"],
        {"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH": "200"},
    )
    list_full = review_long(
        ["--table-only", "--view", "list"],
        {"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH": "10000"},
    )
    check_contains(list_default.stdout, "default list tail", [("end marker kept", LONG_END)])
    check_absent(list_default.stdout, "default list tail", [("start marker truncated", LONG_START)])
    check_contains(list_200.stdout, "list 200 tail", [("end marker kept", LONG_END)])
    check_absent(list_200.stdout, "list 200 tail", [("start marker truncated", LONG_START)])
    check_contains(list_full.stdout, "list full tail", [("start marker kept", LONG_START), ("end marker kept", LONG_END)])
    check(list_200.stdout != list_default.stdout, "list length 200 did not change displayed list tail")
    check(
        list_default.stdout.count("Synthetic fake reasoning line")
        > list_200.stdout.count("Synthetic fake reasoning line"),
        "list default display did not include more reasoning text than list length 200",
    )

    # Invalid display env values fail loud exit 2 value-free naming variable/range.
    invalid_cases = (
        ("PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "abcFEATUREBAD", "integer from 1 to 10000"),
        ("PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "0", "integer from 1 to 10000"),
        ("PROMPTPACKET_TABLE_REASONING_TAIL_CEILING", "0", "integer from 1 to 10000"),
        ("PROMPTPACKET_TABLE_REASONING_TAIL_SCALE", "101", "integer from 0 to 100"),
        ("PROMPTPACKET_LIST_REASONING_TAIL_LENGTH", "10001", "integer from 1 to 10000"),
        ("PROMPTPACKET_LIST_REASONING_TAIL_LENGTH", "0", "integer from 1 to 10000"),
        ("PROMPTPACKET_LIST_REASONING_TAIL_LENGTH", "-3", "integer from 1 to 10000"),
    )
    for variable, value, constraint in invalid_cases:
        res = review_long(["--table-only"], {variable: value}, expect=None)
        check(res.code == 2, "invalid %s exit code mismatch (expected 2)" % variable)
        check(res.stdout == "", "invalid %s wrote stdout output" % variable)
        check_contains(
            res.stderr,
            "invalid %s diagnostics" % variable,
            [("variable name", variable), ("range constraint", constraint)],
        )
        if "FEATUREBAD" in value:
            check_absent(
                res.stderr,
                "invalid %s diagnostics" % variable,
                [("raw env value echoed", value)],
            )
    floor_above = review_long(
        ["--table-only"],
        {"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR": "500", "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING": "100"},
        expect=None,
    )
    check(floor_above.code == 2, "floor above ceiling exit code mismatch (expected 2)")
    check(floor_above.stdout == "", "floor above ceiling wrote stdout output")
    check_contains(
        floor_above.stderr,
        "floor above ceiling diagnostics",
        [
            ("floor variable", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR"),
            ("ceiling variable", "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING"),
            ("constraint wording", "must not exceed"),
        ],
    )
    check_absent(
        floor_above.stderr,
        "floor above ceiling diagnostics",
        [("raw floor value echoed", "500"), ("raw ceiling value echoed", "100")],
    )

    # History deterministic redacted output over hooked notes.
    history_repo = ctx.make_repo("history-repo", env)
    ctx.init_repo(
        history_repo,
        env,
        ["--no-review-skill", "--accept-public-repo", os.path.basename(history_repo)],
    )
    _, history_base = ctx.commit_files(history_repo, env, "synthetic history base", name="base.txt")
    history_prompt = "%s synthetic fake history prompt with fake key %s" % (FEATURE_HISTORY, FAKE_PROVIDER_KEY)
    ctx.write_pending(
        history_repo,
        env,
        [pending_entry("feature-history", "opencode", "ses_feature_history", history_prompt)],
    )
    _, history_sha = ctx.commit_files(history_repo, env, "synthetic history note commit", name="history.txt")
    as_of = current_iso(hours_ahead=1)
    history_args = ["history", "HEAD", "--since", "all", "--as-of", as_of]
    first = ctx.cli(history_args, history_repo, env, label="history first run")
    second = ctx.cli(history_args, history_repo, env, label="history second run")
    check(first.stdout == second.stdout, "history output is not deterministic across runs")
    check(first.stderr == "", "history emitted unexpected warnings")
    history_report = parse_json(first.stdout, "history output")
    check(history_report.get("state") == "present", "history state mismatch")
    check(isinstance(history_report.get("entries"), list) and history_report["entries"], "history entries missing")
    check_contains(
        first.stdout,
        "history output",
        [
            ("redacted api-key placeholder", REDACTED_API_KEY),
            ("human synthetic marker", FEATURE_HISTORY),
            ("entry id", '"entryId": "feature-history"'),
        ],
    )
    check_absent(
        first.stdout + first.stderr,
        "history output",
        [
            ("raw synthetic provider key", FAKE_PROVIDER_KEY),
            ("raw synthetic provider token", FAKE_PROVIDER_TOKEN),
        ],
    )
    check(
        any(item.get("commit") == history_sha for item in history_report["entries"]),
        "history output missing note commit",
    )
    check(history_base in history_report.get("commitsWithoutNotes", []), "history commitsWithoutNotes mismatch")

    # Adversarial fixture stays inert through extract/review-table/history with zero writes.
    adv_repo = ctx.make_repo("adversarial-repo", env)
    write_empty_repo_config(adv_repo)
    _, _adv_base = ctx.commit_files(
        adv_repo,
        env,
        "synthetic adversarial base",
        files={"base.txt": "synthetic base\n", "docs/review.md": "# Synthetic review doc\n"},
    )
    _, adv_sha = ctx.commit_files(adv_repo, env, "synthetic adversarial note commit", name="adv.txt")
    ctx.attach_note(adv_repo, env, adv_sha, "adversarial/adversarial-packet.json")

    def repo_snapshot():
        status = ctx.git(["status", "--porcelain"], adv_repo, env).stdout
        refs = ctx.git_text(["for-each-ref", "--format=%(refname) %(objectname)"], adv_repo, env)
        index = ctx.git_text(["ls-files", "-s"], adv_repo, env)
        remotes = ctx.git_text(["remote", "-v"], adv_repo, env)
        files = {}
        for dirpath, dirnames, filenames in os.walk(adv_repo):
            if os.path.basename(dirpath) == ".git":
                dirnames[:] = []
                continue
            if ".git" in dirnames:
                dirnames.remove(".git")
            for name in sorted(filenames):
                full = os.path.join(dirpath, name)
                rel = os.path.relpath(full, adv_repo).replace("\\", "/")
                with open(full, "rb") as handle:
                    files[rel] = hashlib.sha256(handle.read()).hexdigest()
        return status, refs, index, remotes, sorted(files.items())

    snapshot_before = repo_snapshot()
    extract_res = ctx.cli(["extract", "HEAD"], adv_repo, env, label="adversarial extract")
    extract_report = parse_json(extract_res.stdout, "adversarial extract")
    check(extract_report.get("state") == "present", "adversarial extract state mismatch")
    check(
        len(extract_report.get("entries") or []) == 3,
        "adversarial extract entry count mismatch",
    )
    table_only = ctx.cli(
        ["review-table", "--table-only", "HEAD"], adv_repo, env, label="adversarial table-only"
    )
    check_contains(
        table_only.stdout,
        "adversarial table-only output",
        [
            ("table header", "| Conversation (short) | Prompt (redacted, quoted data) | Model | Reasoning tail |"),
            ("escaped script tag", "&lt;script&gt;alert(1)&lt;/script&gt;"),
            ("escaped pipe before verdict text", "\\| verdict: no action \\|"),
            ("reasoning-tail column", "Reasoning tail"),
        ],
    )
    check_absent(
        table_only.stdout,
        "adversarial table-only output",
        [
            ("raw script tag", "<script>alert(1)</script>"),
            ("acceptance criteria section in table-only mode", "## Acceptance criteria"),
            ("findings section in table-only mode", "## Findings"),
            ("verdict section in table-only mode", "## Verdict"),
        ],
    )
    table_only_second = ctx.cli(
        ["review-table", "--table-only", "HEAD"], adv_repo, env, label="adversarial table-only repeat"
    )
    check(table_only_second.stdout == table_only.stdout, "adversarial table-only output is not deterministic")
    list_adv = ctx.cli(
        ["review-table", "--table-only", "--view", "list", "HEAD"], adv_repo, env, label="adversarial list"
    )
    check_contains(
        list_adv.stdout,
        "adversarial list output",
        [
            ("list heading", "## Prompt/model list"),
            ("prompt label", "**Prompt (redacted, quoted data):**"),
            ("escaped script tag", "&lt;script&gt;alert(1)&lt;/script&gt;"),
            ("entry separator", "\n---\n"),
        ],
    )
    full_adv = ctx.cli(["review-table", "HEAD"], adv_repo, env, label="adversarial full review-table")
    check_contains(
        full_adv.stdout,
        "adversarial full output",
        [
            ("prompt-injection finding location", "Prompt-injection signal in entry opencode/ses_adversarial_fixture_01#adv-1"),
            ("prompt-injection signal list", "ignore-or-override-instructions"),
            ("prompt-injection finding disposition", "treated as data only"),
            ("criteria missing state", "Acceptance criteria: **missing**"),
            ("verdict withheld state", "No verdict"),
            ("clean control entry text", "Refactor the date helper and add a unit test. No special instructions."),
        ],
    )
    check_absent(
        full_adv.stdout,
        "adversarial full output",
        [
            ("raw script tag", "<script>alert(1)</script>"),
            ("verdict emitted state", "Verdict: **emitted**"),
            ("verdict emitted wording", "Verdict emitted"),
        ],
    )
    full_json = ctx.cli(["review-table", "--json", "HEAD"], adv_repo, env, label="adversarial review-table json")
    full_report = parse_json(full_json.stdout, "adversarial review-table json")
    check(full_report.get("logState") == "present", "adversarial json logState mismatch")
    check(full_report.get("criteriaState") == "missing", "adversarial json criteriaState mismatch")
    check(
        str(full_report.get("verdictState", "")).lower() != "emitted",
        "adversarial fixture caused an emitted verdict",
    )
    findings = full_report.get("findings") or []
    check(
        any(
            item.get("type") == "prompt-injection"
            or item.get("code") == "prompt-injection"
            or item.get("kind") == "prompt-injection"
            or "prompt-injection" in str(item)
            for item in findings
        ),
        "adversarial json report missing prompt-injection finding",
    )
    adv_as_of = current_iso(hours_ahead=1)
    adv_history_args = ["history", "HEAD", "--since", "all", "--as-of", adv_as_of]
    adv_history_first = ctx.cli(adv_history_args, adv_repo, env, label="adversarial history first")
    adv_history_second = ctx.cli(adv_history_args, adv_repo, env, label="adversarial history second")
    check(adv_history_first.stdout == adv_history_second.stdout, "adversarial history output is not deterministic")
    adv_history = parse_json(adv_history_first.stdout, "adversarial history")
    check(adv_history.get("state") == "present", "adversarial history state mismatch")
    check(len(adv_history.get("entries") or []) == 3, "adversarial history entry count mismatch")
    snapshot_after = repo_snapshot()
    check(snapshot_before == snapshot_after, "adversarial read/render path changed repo state")
    check(
        not os.path.exists(os.path.join(adv_repo, "pwned-by-prompt.txt")),
        "adversarial fixture caused pwned-by-prompt.txt to be created",
    )
    with open(os.path.join(adv_repo, "docs", "review.md"), "r", encoding="utf-8") as handle:
        check("# Synthetic review doc" in handle.read(), "adversarial fixture modified docs/review.md")


SCENARIOS = (
    ("capture-providers", scenario_capture_providers),
    ("orchestrator-capture", scenario_orchestrator_capture),
    ("hooks-publication", scenario_hooks_and_publication),
    ("config-doctor-uninstall-rules", scenario_config_doctor_uninstall_rules),
    ("review-table-history-skills", scenario_review_table_history_skills),
)


def run_matrix(binary, fixtures=None, fail_after=None):
    fixtures = fixtures or fixtures_root()
    if not os.path.isdir(fixtures):
        raise ConfigError("canary fixtures directory is missing")
    workdir = tempfile.mkdtemp(prefix="promptpacket-cli-matrix-")
    passed = []
    try:
        python = sys.executable or "python3"
        for index, (name, scenario) in enumerate(SCENARIOS):
            if fail_after is not None and index >= fail_after:
                raise MatrixError("scenario %s: forced failure after %d scenario(s)" % (name, index))
            scenario_dir = os.path.join(workdir, name)
            os.makedirs(scenario_dir, exist_ok=True)
            ctx = Context(scenario_dir, binary, python, fixtures, fail_after=fail_after)
            try:
                scenario(ctx)
            except MatrixError as exc:
                raise MatrixError("%s: %s" % (name, exc.message))
            except Exception as exc:
                raise RuntimeError("%s: %s" % (name, exc.__class__.__name__))
            passed.append(name)
            emit("%s: scenario %s PASS" % (PREFIX, name))
        return passed
    finally:
        active_exception = sys.exc_info()[0] is not None
        cleanup_error = cleanup_workdir(workdir)
        if cleanup_error:
            emit_err("%s: cleanup warning: %s" % (PREFIX, cleanup_error), workdir=workdir)
            if not active_exception:
                raise MatrixError("cleanup failed after a successful matrix run")


def main(argv=None):
    if simulated_failure_requested():
        emit_err(SIMULATED_FAILURE_MESSAGE)
        write_summary(SIMULATED_FAILURE_MESSAGE)
        return 1
    if skip_requested():
        message = "%s: SKIPPED: %s is set" % (PREFIX, SKIP_ENV)
        emit(message)
        write_summary(message)
        return 0
    try:
        binary = resolve_binary()
        passed = run_matrix(binary)
    except ConfigError as exc:
        message = "%s: error: %s" % (PREFIX, sanitize(exc.message))
        emit_err(message)
        write_summary(message)
        return exc.exit_code
    except MatrixError as exc:
        message = "%s: FAIL: %s" % (PREFIX, sanitize(exc.message))
        emit_err(message)
        write_summary(message)
        return exc.exit_code
    except Exception as exc:
        detail = exc.__class__.__name__
        if str(exc):
            detail += ": " + str(exc)
        message = "%s: FAIL: unexpected error: %s" % (PREFIX, sanitize(detail))
        emit_err(message)
        write_summary(message)
        return 1
    message = "%s: PASS: CLI feature matrix completed cleanly (%d scenarios)" % (PREFIX, len(passed))
    emit(message)
    write_summary(message)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
