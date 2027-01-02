#!/usr/bin/env python3
"""Env-driven live forge canary for promptpacket (issue #11).

Python 3 standard library only. The script is deliberately generic and
maintainer-agnostic: organization/project/repository/credentials come from
environment variables, so the same script runs in the scheduled GitHub Actions
canary and locally against a developer's own forge/test repo.

CI failures or unconfigured environments skip cleanly with exit code 0 and a
``CANARY SKIPPED: ...`` line. Unsupported/malformed configuration is a usage
error (exit 2). Forge credentials that are invalid/expired fail loudly and
distinctly with exit code 3 so they are never mistaken for a tool regression.
Assertion/tool failures exit 1.

The script never stores a raw prompt and never prints or logs tokens/PATs or
secrets: synthetic marker fixtures only ("Synthetic"/"fake"), synthetic token
values only, and every emitted/subprocess error line is passed through a
secret scrubber. Git authentication uses a credential helper supplied through
environment-only git config (never argv or committed config).
"""

import base64
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import stat
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

MARKER = "<!-- promptpacket-pr-comment -->"

# Synthetic marker fixture identities. `ses_canary1` is exactly 12 characters so
# the review-table short conversation label keeps it unchanged.
CONVERSATION_SOURCE = "opencode"
CONVERSATION_ID = "ses_canary1"
CONVERSATION_LABEL = "opencode/ses_canary1"
MODEL_NAME = "Synthetic Canary Model"
MODEL_VERSION = "0.1"
MODEL_RAW_ID = "synthetic/canary-model"
MODEL_LABEL = "Synthetic Canary Model 0.1"

# Synthetic org-only rule markers. The private org rules canary repo pins:
#   canary-org-only-token: pattern ORGONLY_[A-Za-z0-9]{12,} type token
# ORGONLY_FAKE1234567890 is the documented fixture marker; built-in entropy
# tier redacts it first as [REDACTED:secret], while the low-entropy suffix
# ORGONLY_FAKEAAAAAAAA is ONLY caught by the org rule (built-ins leave it
# untouched), proving the org-only layer produced [REDACTED:token].
ORG_RAW_HIGH = "ORGONLY_FAKE1234567890"
ORG_RAW_LOW = "ORGONLY_FAKEAAAAAAAA"
ORG_REDACTED_TOKEN = "[REDACTED:token]"

GIT_NOTE_REF = "refs/notes/promptpacket"

SUMMARY_MAX_LENGTH = 400
SIMULATED_FAILURE_MESSAGE = "canary: FAIL: simulated canary failure (manual dispatch input)"
UPSTREAM_HEADER_PREFIX = "# Upstream source: promptpacket examples/"


class CanaryError(Exception):
    exit_code = 1

    def __init__(self, message):
        super().__init__(message)
        self.message = message


class ConfigError(CanaryError):
    exit_code = 2


class CredentialError(CanaryError):
    exit_code = 3


class SkipCanary(Exception):
    pass


_SECRETS = []


def register_secret(value):
    if value and value not in _SECRETS:
        _SECRETS.append(value)


def sanitize(text):
    """Scrub every configured credential (and its basic-auth encoding)."""
    if text is None:
        return ""
    result = str(text)
    for secret in _SECRETS:
        if not secret:
            continue
        result = result.replace(secret, "[REDACTED]")
        try:
            encoded = base64.b64encode((":" + secret).encode("utf-8")).decode("ascii")
            result = result.replace(encoded, "[REDACTED]")
        except Exception:
            pass
    return result


def emit(message, stream=None):
    print(sanitize(message), file=stream or sys.stdout, flush=True)


def emit_err(message):
    emit(message, stream=sys.stderr)


def write_summary(message):
    """Write one sanitized bounded single-line summary when the env requests it."""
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
        emit_err("canary: warning: could not write canary summary file")


def simulated_failure_requested():
    return env_str("PROMPTPACKET_CANARY_SIMULATE_FAILURE").lower() in ("1", "true", "yes", "on")


def env_str(name, default=""):
    value = os.environ.get(name)
    if value is None:
        return default
    return value.strip()


def parse_positive_seconds(name, default):
    raw = env_str(name)
    if raw == "":
        return float(default)
    try:
        value = float(raw)
    except ValueError:
        raise ConfigError("%s must be a positive number of seconds" % name)
    if not (value > 0.0):
        raise ConfigError("%s must be a positive number of seconds" % name)
    return value


def _parse_url(value):
    try:
        return urllib.parse.urlparse(value)
    except Exception:
        return None


def validate_source_value(value, label):
    """Reject credential-bearing/unsafe URLs and values before config use.

    Mirrors the committed orgRules.source restrictions from issue #14 without
    ever echoing a credential or userinfo in the error message.
    """
    if value == "":
        return
    if value.strip() != value:
        raise ConfigError("%s must not have leading or trailing whitespace" % label)
    if value.startswith("-"):
        raise ConfigError("%s must not start with '-'" % label)
    for ch in value:
        if ord(ch) <= 0x20 or ord(ch) == 0x7F:
            raise ConfigError("%s must not contain whitespace or control characters" % label)
    if "?" in value or "#" in value:
        raise ConfigError("%s must not include a query string or fragment (never embed credentials)" % label)
    if "::" in value:
        raise ConfigError("%s must not use git remote-helper syntax" % label)
    if "://" in value:
        parsed = _parse_url(value)
        if parsed is None or not parsed.scheme:
            raise ConfigError("%s is not a valid URL" % label)
        scheme = parsed.scheme.lower()
        if scheme not in ("http", "https", "ssh", "git", "file"):
            raise ConfigError("%s URL scheme is not allowed (use http, https, ssh, git or file)" % label)
        if scheme in ("http", "https", "ssh", "git") and not parsed.hostname:
            raise ConfigError("%s URL must include a host" % label)
        if parsed.username is not None or parsed.password is not None:
            if scheme == "ssh" and parsed.username == "git" and parsed.password is None:
                return
            raise ConfigError(
                "%s must not embed credentials or userinfo; use the git credential helper/askpass or CI env instead"
                % label
            )
        return
    if "@" in value:
        at = value.index("@")
        user = value[:at]
        rest = value[at + 1:]
        if user == "git" and ":" in rest and not rest.startswith(":") and not any(c in user for c in "/\\:"):
            return
        raise ConfigError(
            "%s must not embed credentials or userinfo; use the git credential helper/askpass or CI env instead"
            % label
        )


def source_scheme(value):
    if "://" in value:
        parsed = _parse_url(value)
        if parsed is not None and parsed.scheme:
            return parsed.scheme.lower()
    return ""


def source_host(value):
    if not value:
        return ""
    if "://" in value:
        parsed = _parse_url(value)
        if parsed is not None and parsed.hostname:
            return parsed.hostname.lower()
        return ""
    if "@" in value and not (len(value) >= 2 and value[1] == ":"):
        at = value.index("@")
        rest = value[at + 1:]
        colon = rest.find(":")
        if colon > 0:
            return rest[:colon].lower()
    return ""


def is_local_source(value):
    if not value:
        return False
    if "://" in value:
        return source_scheme(value) == "file"
    if "@" in value:
        at = value.index("@")
        rest = value[at + 1:]
        if ":" in rest and not rest.startswith(":") and len(value) >= 2 and not (len(value) >= 2 and value[1] == ":"):
            return False
    return True


def canonicalize_local_source(value):
    if "://" in value:
        return value
    try:
        return Path(os.path.abspath(value)).as_uri()
    except Exception:
        return os.path.abspath(value)


def sh_single_quote(value):
    return "'" + value.replace("'", "'\\''") + "'"


def credential_helper_command():
    python_path = (sys.executable or "python3").replace("\\", "/")
    script_path = os.path.abspath(__file__).replace("\\", "/")
    return "!" + sh_single_quote(python_path) + " " + sh_single_quote(script_path) + " git-credential"


def credential_helper_main():
    """Git credential helper entry point (env-only credentials; no logs)."""
    try:
        raw = sys.stdin.read()
    except Exception:
        return 1
    fields = {}
    for line in raw.splitlines():
        if "=" in line:
            key, value = line.split("=", 1)
            fields[key.strip().lower()] = value.strip()
    host = fields.get("host", "").lower()
    if not host:
        return 0
    try:
        table = json.loads(os.environ.get("PROMPTPACKET_CANARY_GIT_AUTH_JSON", "") or "{}")
    except Exception:
        return 0
    for entry in table.get("entries") or []:
        if str(entry.get("host", "")).lower() != host:
            continue
        username = entry.get("username", "")
        token = entry.get("token", "")
        if not token:
            continue
        sys.stdout.write("username=%s\npassword=%s\n" % (username, token))
        sys.stdout.flush()
        return 0
    return 0


def git_env(auth_entries=None):
    env = dict(os.environ)
    # The local debugging rules override must never be load-bearing in a canary.
    env.pop("PROMPTPACKET_RULES_FILE", None)
    env.pop("PROMPTPACKET_CANARY_GIT_AUTH_JSON", None)
    env["GIT_TERMINAL_PROMPT"] = "0"
    # Canary pushes branches/notes explicitly; the pre-push hook performs no
    # implicit remote writes and needs no recursion-guard environment.
    if not auth_entries:
        return env
    entries = []
    for host, username, token in auth_entries:
        if host and token:
            entries.append({"host": host.lower(), "username": username, "token": token})
    if not entries:
        return env
    env["PROMPTPACKET_CANARY_GIT_AUTH_JSON"] = json.dumps({"entries": entries})
    try:
        count = int(env.get("GIT_CONFIG_COUNT", "0") or "0")
    except ValueError:
        count = 0
    # Reset existing credential helpers, then install our env-only helper.
    # Values live only in the child process environment, never argv/repo config.
    env["GIT_CONFIG_COUNT"] = str(count + 2)
    env["GIT_CONFIG_KEY_%d" % count] = "credential.helper"
    env["GIT_CONFIG_VALUE_%d" % count] = ""
    env["GIT_CONFIG_KEY_%d" % (count + 1)] = "credential.helper"
    env["GIT_CONFIG_VALUE_%d" % (count + 1)] = credential_helper_command()
    return env


def run_git(args, cwd=None, auth_entries=None, check=True, input_bytes=None):
    env = git_env(auth_entries)
    proc = subprocess.run(
        ["git"] + list(args),
        cwd=cwd,
        env=env,
        input=input_bytes,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    if check and proc.returncode != 0:
        detail = sanitize(proc.stderr.decode("utf-8", "replace")).strip()
        detail = detail[:300]
        cmd_label = " ".join(args[:2])
        raise CanaryError("git %s failed (exit %d)%s" % (cmd_label, proc.returncode, (": " + detail) if detail else ""))
    return proc


def git_text(args, cwd=None, auth_entries=None, check=True, input_bytes=None):
    proc = run_git(args, cwd=cwd, auth_entries=auth_entries, check=check, input_bytes=input_bytes)
    return proc.stdout.decode("utf-8", "replace").strip()


def parse_repo_slug(value, label):
    validate_source_value(value, label)
    parts = value.split("/")
    if len(parts) != 2 or not parts[0] or not parts[1] or any("\\" in p or p.startswith(".") for p in parts):
        raise ConfigError("%s must be owner/repo" % label)
    return parts[0], parts[1]


class Settings:
    pass


def load_settings():
    forge = env_str("PROMPTPACKET_CANARY_FORGE").lower()
    if not forge:
        raise SkipCanary("PROMPTPACKET_CANARY_FORGE is not set (github or azuredevops)")
    if forge not in ("github", "azuredevops"):
        raise ConfigError("unsupported PROMPTPACKET_CANARY_FORGE value; expected 'github' or 'azuredevops'")

    settings = Settings()
    settings.forge = forge
    settings.poll_timeout = parse_positive_seconds("PROMPTPACKET_CANARY_POLL_TIMEOUT", 300.0)
    settings.poll_interval = parse_positive_seconds("PROMPTPACKET_CANARY_POLL_INTERVAL", 5.0)
    settings.bin_env = env_str("PROMPTPACKET_BIN") or "promptpacket"

    if forge == "github":
        repository = env_str("PROMPTPACKET_CANARY_GITHUB_REPOSITORY")
        token = env_str("PROMPTPACKET_CANARY_GITHUB_TOKEN")
        register_secret(token)
        missing = []
        if not repository:
            missing.append("PROMPTPACKET_CANARY_GITHUB_REPOSITORY")
        if not token:
            missing.append("PROMPTPACKET_CANARY_GITHUB_TOKEN")
        if missing:
            raise SkipCanary("GitHub canary environment is not configured; missing " + ", ".join(missing))
        owner, repo = parse_repo_slug(repository, "PROMPTPACKET_CANARY_GITHUB_REPOSITORY")
        api_url = (env_str("PROMPTPACKET_CANARY_GITHUB_API_URL") or "https://api.github.com").rstrip("/")
        validate_source_value(api_url, "PROMPTPACKET_CANARY_GITHUB_API_URL")
        if "://" not in api_url or source_scheme(api_url) not in ("http", "https") or not source_host(api_url):
            raise ConfigError("PROMPTPACKET_CANARY_GITHUB_API_URL must be an http(s) URL with a host")
        git_url = env_str("PROMPTPACKET_CANARY_GITHUB_GIT_URL") or ("https://github.com/%s.git" % repository)
        validate_source_value(git_url, "PROMPTPACKET_CANARY_GITHUB_GIT_URL")
        settings.repository = repository
        settings.owner = owner
        settings.repo = repo
        settings.token = token
        settings.api_url = api_url
        settings.git_url = git_url
        settings.base_branch = env_str("PROMPTPACKET_CANARY_GITHUB_BASE_BRANCH") or "main"
        return settings

    organization = env_str("PROMPTPACKET_CANARY_ADO_ORGANIZATION")
    project = env_str("PROMPTPACKET_CANARY_ADO_PROJECT")
    repository = env_str("PROMPTPACKET_CANARY_ADO_REPOSITORY")
    pat = env_str("PROMPTPACKET_CANARY_ADO_PAT")
    register_secret(pat)
    missing = []
    if not organization:
        missing.append("PROMPTPACKET_CANARY_ADO_ORGANIZATION")
    if not project:
        missing.append("PROMPTPACKET_CANARY_ADO_PROJECT")
    if not repository:
        missing.append("PROMPTPACKET_CANARY_ADO_REPOSITORY")
    if not pat:
        missing.append("PROMPTPACKET_CANARY_ADO_PAT")
    if missing:
        raise SkipCanary("Azure DevOps canary environment is not configured; missing " + ", ".join(missing))
    collection_uri = (env_str("PROMPTPACKET_CANARY_ADO_COLLECTION_URI") or ("https://dev.azure.com/%s" % organization)).rstrip("/")
    validate_source_value(collection_uri, "PROMPTPACKET_CANARY_ADO_COLLECTION_URI")
    if "://" not in collection_uri or source_scheme(collection_uri) not in ("http", "https") or not source_host(collection_uri):
        raise ConfigError("PROMPTPACKET_CANARY_ADO_COLLECTION_URI must be an http(s) URL with a host")
    git_url = env_str("PROMPTPACKET_CANARY_ADO_GIT_URL") or (
        "https://dev.azure.com/%s/%s/_git/%s"
        % (
            urllib.parse.quote(organization, safe=""),
            urllib.parse.quote(project, safe=""),
            urllib.parse.quote(repository, safe=""),
        )
    )
    validate_source_value(git_url, "PROMPTPACKET_CANARY_ADO_GIT_URL")
    settings.organization = organization
    settings.project = project
    settings.repository = repository
    settings.pat = pat
    settings.collection_uri = collection_uri
    settings.git_url = git_url
    settings.base_branch = env_str("PROMPTPACKET_CANARY_ADO_BASE_BRANCH") or "main"
    return settings


def github_repo_api(settings):
    return "%s/repos/%s/%s" % (
        settings.api_url,
        urllib.parse.quote(settings.owner, safe=""),
        urllib.parse.quote(settings.repo, safe=""),
    )


def ado_repo_api(settings):
    return "%s/%s/_apis/git/repositories/%s" % (
        settings.collection_uri,
        urllib.parse.quote(settings.project, safe=""),
        urllib.parse.quote(settings.repository, safe=""),
    )


def api_headers(settings):
    headers = {
        "Accept": "application/json",
        "User-Agent": "promptpacket-canary",
    }
    if settings.forge == "github":
        headers["Accept"] = "application/vnd.github+json"
        headers["Authorization"] = "Bearer " + settings.token
        headers["X-GitHub-Api-Version"] = "2022-11-28"
    else:
        headers["Authorization"] = "Basic " + base64.b64encode((":" + settings.pat).encode("utf-8")).decode("ascii")
    return headers


def github_credential_error(detail):
    return CredentialError(
        "GitHub canary token is invalid or expired (%s); this is a credential problem, not a tool regression. "
        "Rotate the canary token secret and re-run." % detail
    )


def ado_credential_error(detail):
    return CredentialError(
        "Azure DevOps PAT is expired or invalid (%s); this is a credential problem, not a tool regression. "
        "Rotate the PAT secret (PROMPTPACKET_CANARY_ADO_PAT) and re-run." % detail
    )


def _ado_invalid_pat_detail(status, headers, body, final_url):
    if status in (203, 401):
        return "HTTP %d" % status
    content_type = (headers.get("Content-Type") or headers.get("content-type") or "").lower()
    text = body[:8192].decode("utf-8", "replace")
    lower = text.lower()
    url_lower = (final_url or "").lower()
    htmlish = "text/html" in content_type or lower.lstrip().startswith(("<html", "<!doctype html"))
    signin_words = ("sign in", "signin", "sign-in", "login.microsoftonline", "aadsts", "authorization_required")
    if htmlish and any(word in lower for word in signin_words):
        return "sign-in HTML response (invalid or expired PAT)"
    if "login.microsoftonline" in url_lower or "/signin" in url_lower or "/login" in url_lower:
        if htmlish or not text.strip().startswith("{"):
            return "sign-in redirect response (invalid or expired PAT)"
    return ""


def http_json(settings, method, url, payload=None):
    headers = api_headers(settings)
    data = None
    if payload is not None:
        data = json.dumps(payload).encode("utf-8")
        headers["Content-Type"] = "application/json"
    request = urllib.request.Request(url, data=data, method=method, headers=headers)
    path_only = urllib.parse.urlparse(url).path
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            final_url = response.geturl()
            body = response.read()
            status = response.status
            resp_headers = {k: v for k, v in response.headers.items()}
    except urllib.error.HTTPError as err:
        body = err.read() if err.fp is not None else b""
        status = err.code
        resp_headers = {k: v for k, v in (err.headers.items() if err.headers else [])}
        final_url = err.geturl() if hasattr(err, "geturl") else url
        if settings.forge == "github" and status in (203, 401):
            raise github_credential_error("HTTP %d" % status)
        if settings.forge == "azuredevops":
            detail = _ado_invalid_pat_detail(status, resp_headers, body, final_url)
            if detail:
                raise ado_credential_error(detail)
        raise CanaryError("%s API %s %s failed: HTTP %d" % (settings.forge, method, path_only, status))
    except urllib.error.URLError as err:
        raise CanaryError("%s API %s %s request failed: %s" % (settings.forge, method, path_only, sanitize(err.reason)))
    if settings.forge == "azuredevops":
        detail = _ado_invalid_pat_detail(status, resp_headers, body, final_url)
        if detail and status in (203, 401):
            raise ado_credential_error(detail)
        if detail and status == 200 and ("text/html" in ((resp_headers.get("Content-Type") or "").lower()) or body[:64].lstrip().startswith(b"<")):
            raise ado_credential_error(detail)
    if status < 200 or status >= 300:
        raise CanaryError("%s API %s %s failed: HTTP %d" % (settings.forge, method, path_only, status))
    if not body.strip():
        return {}
    try:
        return json.loads(body.decode("utf-8"))
    except Exception:
        raise CanaryError("%s API %s %s returned a non-JSON response" % (settings.forge, method, path_only))


def preflight(settings):
    if settings.forge == "github":
        data = http_json(settings, "GET", github_repo_api(settings))
    else:
        data = http_json(settings, "GET", ado_repo_api(settings) + "?api-version=7.1")
    if not isinstance(data, dict):
        raise CanaryError("%s preflight returned an unexpected response" % settings.forge)


def target_auth_entries(settings):
    host = source_host(settings.git_url)
    if not host or source_scheme(settings.git_url) not in ("http", "https"):
        return []
    if settings.forge == "github":
        return [(host, "x-access-token", settings.token)]
    return [(host, "canary", settings.pat)]


class OrgRules:
    def __init__(self, source, path, commit, sha256, token):
        self.source = source
        self.path = path
        self.commit = commit
        self.sha256 = sha256
        self.token = token


def resolve_org_rules(settings, workdir):
    source_override = env_str("PROMPTPACKET_CANARY_ORG_RULES_SOURCE")
    repository = env_str("PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY")
    path = env_str("PROMPTPACKET_CANARY_ORG_RULES_PATH") or "rules.json"
    token = env_str("PROMPTPACKET_CANARY_ORG_RULES_TOKEN") or env_str("PROMPTPACKET_CANARY_GITHUB_TOKEN")
    register_secret(token)

    if source_override:
        validate_source_value(source_override, "PROMPTPACKET_CANARY_ORG_RULES_SOURCE")
        source = canonicalize_local_source(source_override) if is_local_source(source_override) else source_override
        from_override = True
    elif repository:
        validate_source_value("https://github.com/" + repository + ".git", "PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY")
        parts = repository.split("/")
        if len(parts) != 2 or not parts[0] or not parts[1]:
            raise ConfigError("PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY must be owner/repo")
        source = "https://github.com/%s.git" % repository
        from_override = False
    else:
        return None, "PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY/SOURCE is not configured"

    if source_scheme(source) in ("http", "https") and not token:
        return None, "PROMPTPACKET_CANARY_ORG_RULES_TOKEN is not configured"

    commit_override = ""
    sha_override = ""
    if from_override:
        commit_override = env_str("PROMPTPACKET_CANARY_ORG_RULES_COMMIT")
        sha_override = env_str("PROMPTPACKET_CANARY_ORG_RULES_SHA256")
        if commit_override and not re.fullmatch(r"[0-9a-f]{40}", commit_override):
            raise ConfigError(
                "PROMPTPACKET_CANARY_ORG_RULES_COMMIT must be a full 40-character lowercase hex commit SHA"
            )
        if sha_override:
            if re.fullmatch(r"[0-9a-f]{64}", sha_override):
                sha_override = "sha256:" + sha_override
            if not re.fullmatch(r"sha256:[0-9a-f]{64}", sha_override):
                raise ConfigError(
                    "PROMPTPACKET_CANARY_ORG_RULES_SHA256 must be sha256:<64 lowercase hex characters>"
                )

    auth = org_auth_entries(source, token)
    commit, sha = resolve_org_pin(workdir, source, path, commit_override, sha_override, auth)
    return OrgRules(source, path, commit, sha, token), ""


def org_auth_entries(source, token):
    if not token:
        return []
    if source_scheme(source) not in ("http", "https"):
        return []
    host = source_host(source)
    if not host:
        return []
    return [(host, "x-access-token", token)]


def resolve_org_pin(workdir, source, path, commit_override, sha_override, auth):
    resolve_dir = os.path.join(workdir, "org-resolve")
    os.makedirs(resolve_dir, exist_ok=True)
    run_git(["init", "-q"], cwd=resolve_dir, auth_entries=auth)
    run_git(
        [
            "fetch",
            "--quiet",
            "--no-tags",
            source,
            "+refs/heads/*:refs/remotes/canary/*",
            "+refs/tags/*:refs/tags/*",
        ],
        cwd=resolve_dir,
        auth_entries=auth,
    )
    if commit_override:
        commit = commit_override
        if run_git(["cat-file", "-e", commit + "^{commit}"], cwd=resolve_dir, auth_entries=auth, check=False).returncode != 0:
            run_git(["fetch", "--quiet", "--no-tags", source, commit], cwd=resolve_dir, auth_entries=auth)
    else:
        proc = run_git(["ls-remote", source, "HEAD"], cwd=resolve_dir, auth_entries=auth, check=False)
        if proc.returncode != 0:
            raise CanaryError("could not resolve org rules source HEAD")
        lines = proc.stdout.decode("utf-8", "replace").strip().splitlines()
        if not lines:
            raise CanaryError("org rules source HEAD could not be resolved")
        commit = lines[0].split()[0].strip()
        if run_git(["cat-file", "-e", commit + "^{commit}"], cwd=resolve_dir, auth_entries=auth, check=False).returncode != 0:
            run_git(["fetch", "--quiet", "--no-tags", source, commit], cwd=resolve_dir, auth_entries=auth)
    blob_proc = run_git(["cat-file", "blob", "%s:%s" % (commit, path)], cwd=resolve_dir, auth_entries=auth, check=False)
    if blob_proc.returncode != 0:
        raise CanaryError("org rules path was not found at the resolved commit")
    computed = "sha256:" + hashlib.sha256(blob_proc.stdout).hexdigest()
    if sha_override:
        if sha_override != computed:
            raise ConfigError(
                "PROMPTPACKET_CANARY_ORG_RULES_SHA256 override does not match the file digest at the pinned commit"
            )
        sha = sha_override
    else:
        sha = computed
    return commit, sha


def init_display_name(settings, clone_dir):
    """Match the displayed repository name init uses for --accept-public-repo."""
    raw = settings.git_url
    if "://" in raw:
        parsed = _parse_url(raw)
        if parsed is not None and parsed.hostname:
            host = parsed.hostname.lower()
            segments = [urllib.parse.unquote(seg) for seg in parsed.path.strip("/").split("/") if seg]
            if host == "github.com" and len(segments) == 2:
                repo = segments[1][:-4] if segments[1].lower().endswith(".git") else segments[1]
                return segments[0] + "/" + repo
            if host == "dev.azure.com" and len(segments) == 4 and segments[2].lower() == "_git":
                repo = segments[3][:-4] if segments[3].lower().endswith(".git") else segments[3]
                return segments[1] + "/" + repo
    # Local/unrecognised remotes fall back to the clone directory basename in init.
    return os.path.basename(os.path.abspath(clone_dir))


def resolve_binary(settings):
    candidate = settings.bin_env or "promptpacket"
    if os.path.dirname(candidate):
        path = os.path.abspath(candidate)
        if not os.path.isfile(path):
            raise CanaryError("promptpacket binary not found at PROMPTPACKET_BIN")
        return path
    found = shutil.which(candidate)
    if not found:
        raise CanaryError("promptpacket binary not found on PATH (set PROMPTPACKET_BIN)")
    return os.path.abspath(found)


class State:
    def __init__(self, settings, workdir):
        self.settings = settings
        self.workdir = workdir
        self.clone_dir = ""
        self.branch = ""
        self.created_commits = []
        self.pr_id = None
        self.auth = target_auth_entries(settings)
        self.org_expected = False
        self.skip_remote_cleanup = False


def clone_target(settings, workdir, clone_dir, auth):
    os.makedirs(workdir, exist_ok=True)
    run_git(
        ["clone", "-q", "--no-tags", "--branch", settings.base_branch, "--single-branch", settings.git_url, clone_dir],
        cwd=workdir,
        auth_entries=auth,
    )
    for key, value in (("user.name", "promptpacket canary"), ("user.email", "canary@example.invalid"), ("commit.gpgsign", "false")):
        run_git(["config", key, value], cwd=clone_dir, auth_entries=auth)


def normalize_target_text(text):
    normalized = text.replace("\r\n", "\n")
    return re.sub(
        r"(?m)^" + re.escape(UPSTREAM_HEADER_PREFIX) + r".*$",
        UPSTREAM_HEADER_PREFIX + "<recorded upstream commit>",
        normalized,
    )


def replace_adaptation_once(text, old, new, label):
    if text.count(old) != 1:
        raise CanaryError(
            "canary upstream example adaptation %s did not match exactly once; update the target copy refresh logic and docs/canary.md" % label
        )
    return text.replace(old, new, 1)


def expected_target_copy(forge, relative_path, upstream_text):
    text = upstream_text.replace("\r\n", "\n")
    if forge == "github" and relative_path == ".github/workflows/promptpacket-pr-comment.yml":
        text = replace_adaptation_once(
            text,
            "\n      PROMPTPACKET_BIN: promptpacket\n",
            "\n      PROMPTPACKET_BIN: bin/promptpacket\n",
            "github PROMPTPACKET_BIN",
        )
    elif forge == "azuredevops" and relative_path == "azure-pipelines/promptpacket-pr-comment.yml":
        text = replace_adaptation_once(
            text,
            "\npool:\n  vmImage: ubuntu-latest\n",
            "\npool: Default\n",
            "azuredevops pool",
        )
        text = replace_adaptation_once(
            text,
            "\n          python3 \"${PROMPTPACKET_COMMENT_SCRIPT:-$BUILD_SOURCESDIRECTORY/azure-pipelines/upsert-pr-comment.py}\" \\\n",
            "\n          if command -v python >/dev/null 2>&1; then python_bin=python; else python_bin=python3; fi\n"
            "          \"$python_bin\" \"${PROMPTPACKET_COMMENT_SCRIPT:-$BUILD_SOURCESDIRECTORY/azure-pipelines/upsert-pr-comment.py}\" \\\n",
            "azuredevops python fallback",
        )
    return normalize_target_text(text)


def target_copy_pairs(forge):
    if forge == "github":
        return (
            (".github/workflows/promptpacket-pr-comment.yml", "examples/github-actions/promptpacket-pr-comment.yml"),
            (".github/promptpacket/upsert-pr-comment.py", "examples/github-actions/upsert-pr-comment.py"),
        )
    return (
        ("azure-pipelines/promptpacket-pr-comment.yml", "examples/azure-devops/promptpacket-pr-comment.yml"),
        ("azure-pipelines/upsert-pr-comment.py", "examples/azure-devops/upsert-pr-comment.py"),
    )


def target_repository_label(settings):
    if settings.forge == "github":
        return settings.repository
    return "%s/%s/%s" % (settings.organization, settings.project, settings.repository)


def read_text_file(path):
    try:
        with open(path, "rb") as handle:
            return handle.read().decode("utf-8")
    except Exception:
        return None


def check_target_copy_drift(settings, clone_dir):
    """Fail loudly before any target mutation when canary target copies are stale."""
    repository_root = Path(__file__).resolve().parents[1]
    problems = []
    for relative_path, upstream_relative in target_copy_pairs(settings.forge):
        upstream_text = read_text_file(repository_root / upstream_relative)
        if upstream_text is None:
            raise CanaryError("canary upstream example file is missing from this checkout: " + upstream_relative)
        expected = expected_target_copy(settings.forge, relative_path, upstream_text)
        target_path = Path(clone_dir) / relative_path
        if not target_path.is_file():
            problems.append("%s (upstream example: %s) is missing" % (relative_path, upstream_relative))
            continue
        actual_text = read_text_file(target_path)
        if actual_text is None:
            problems.append("%s (upstream example: %s) is unreadable" % (relative_path, upstream_relative))
            continue
        if normalize_target_text(actual_text) != expected:
            problems.append(
                "%s (upstream example: %s) differs from the adapted upstream example" % (relative_path, upstream_relative)
            )
    if problems:
        raise CanaryError(
            "STALE CANARY TARGET: %s canary target repository %s has out-of-date example copies: %s. "
            "Refresh the canary target copies (and pinned binaries) per docs/canary.md (Refreshing the canary target copies section) and re-run."
            % (settings.forge, target_repository_label(settings), "; ".join(problems))
        )


def remote_ref_exists(settings, clone_dir, auth, ref):
    proc = run_git(["ls-remote", "--exit-code", "origin", ref], cwd=clone_dir, auth_entries=auth, check=False)
    if proc.returncode == 0:
        return True
    if proc.returncode == 2:
        return False
    detail = sanitize(proc.stderr.decode("utf-8", "replace")).strip()[:200]
    raise CanaryError("could not query remote refs" + (": " + detail if detail else ""))


def fetch_remote_notes(settings, clone_dir, auth):
    if not remote_ref_exists(settings, clone_dir, auth, GIT_NOTE_REF):
        return False
    run_git(
        ["fetch", "-q", "--no-tags", "--force", "origin", "+%s:%s" % (GIT_NOTE_REF, GIT_NOTE_REF)],
        cwd=clone_dir,
        auth_entries=auth,
    )
    return True


def make_branch_name(forge, now=None, token=None):
    stamp = time.strftime("%Y%m%dT%H%M%SZ", time.gmtime(now if now is not None else time.time()))
    rand = token or os.urandom(4).hex()
    return "canary/%s/%s-%s" % (forge, stamp, rand)


def write_file(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    mode = "wb" if isinstance(data, bytes) else "w"
    if isinstance(data, bytes):
        with open(path, "wb") as handle:
            handle.write(data)
    else:
        with open(path, "w", encoding="utf-8", newline="\n") as handle:
            handle.write(data)


def synthetic_entry(prompt):
    # Timestamp relative to run time (one hour ago) so the ~30-day stale attach
    # window never turns the canary fixture into a time bomb.
    recent = time.strftime("%Y-%m-%dT%H:%M:%S.000Z", time.gmtime(time.time() - 3600))
    return {
        "schemaVersion": "promptpacket-log/0.2",
        "entryId": "canary-entry-1",
        "conversation": {"source": CONVERSATION_SOURCE, "id": CONVERSATION_ID},
        "sequence": 1,
        "timestamp": recent,
        "prompt": prompt,
        "model": {"name": MODEL_NAME, "version": MODEL_VERSION, "rawId": MODEL_RAW_ID},
        "promptOrigin": "human",
        "timestampBasis": "prompt",
    }


def encode_note(entries):
    return (json.dumps({"entries": entries}, ensure_ascii=False, separators=(",", ":")) + "\n").encode("utf-8")


def git_dir_absolute(clone_dir, auth):
    path = git_text(["rev-parse", "--absolute-git-dir"], cwd=clone_dir, auth_entries=auth)
    if not os.path.isabs(path):
        path = os.path.join(clone_dir, path)
    return path


def stage_and_commit(clone_dir, auth, files_to_add, message):
    for rel in files_to_add:
        run_git(["add", rel], cwd=clone_dir, auth_entries=auth)
    run_git(["commit", "-q", "-m", message], cwd=clone_dir, auth_entries=auth)
    sha = git_text(["rev-parse", "HEAD"], cwd=clone_dir, auth_entries=auth)
    return sha


def write_promptpacket_config_preserving(root, org, bad_commit=None):
    path = os.path.join(root, ".promptpacket.json")
    data = {}
    if os.path.exists(path):
        try:
            with open(path, "r", encoding="utf-8") as handle:
                existing = json.load(handle)
        except Exception:
            raise CanaryError(".promptpacket.json in the canary target repository is not valid JSON")
        if not isinstance(existing, dict):
            raise CanaryError(".promptpacket.json in the canary target repository must be a JSON object")
        data.update(existing)
    data["orgRules"] = {
        "source": org.source,
        "path": org.path,
        "commit": bad_commit or org.commit,
        "sha256": org.sha256,
    }
    body = json.dumps(data, ensure_ascii=False, indent=2) + "\n"
    write_file(path, body)
    return path


def run_init_in_clone(settings, clone_dir, auth):
    binary = resolve_binary(settings)
    display = init_display_name(settings, clone_dir)
    env = git_env(auth)
    cmd = [binary, "init", "--no-review-skill", "--accept-public-repo", display]
    proc = subprocess.run(
        cmd,
        cwd=clone_dir,
        env=env,
        stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    stdout = proc.stdout.decode("utf-8", "replace")
    stderr = proc.stderr.decode("utf-8", "replace")
    return proc.returncode, stdout, stderr


def scenario_org(state, org):
    settings = state.settings
    auth = state.auth
    clone_dir = state.clone_dir
    org_auth = org_auth_entries(org.source, org.token)

    write_promptpacket_config_preserving(clone_dir, org)
    code, stdout, stderr = run_init_in_clone(settings, clone_dir, org_auth)
    combined = stdout + "\n" + stderr
    if code != 0:
        raise CanaryError("promptpacket init failed in the org-rules canary clone (exit %d): %s" % (code, sanitize(combined)[:300]))
    if "ORG REDACTION RULES ARE NOT IN FORCE" in combined:
        raise CanaryError("promptpacket init warned that org redaction rules are not in force in the success scenario")
    common = git_dir_absolute(clone_dir, auth)
    cache_rules = os.path.join(common, "promptpacket", "org-rules.json")
    cache_meta = os.path.join(common, "promptpacket", "org-rules.meta.json")
    if not os.path.isfile(cache_rules) or not os.path.isfile(cache_meta):
        raise CanaryError("org rules cache was not installed by init in the success scenario")
    with open(cache_rules, "rb") as handle:
        cached_bytes = handle.read()
    if "sha256:" + hashlib.sha256(cached_bytes).hexdigest() != org.sha256:
        raise CanaryError("installed org rules cache digest does not match the pinned orgRules pointer")

    prompt = (
        "Synthetic fake canary prompt for org rules: use %s and %s in the synthetic fixture."
        % (ORG_RAW_HIGH, ORG_RAW_LOW)
    )
    pending_dir = os.path.join(common, "promptpacket")
    os.makedirs(pending_dir, exist_ok=True)
    write_file(os.path.join(pending_dir, "pending.json"), encode_note([synthetic_entry(prompt)]))

    sha = stage_and_commit(
        clone_dir,
        auth,
        [".promptpacket.json"],
        "Synthetic canary org-rules fixture commit",
    )
    state.created_commits.append(sha)

    note = git_text(["notes", "--ref", GIT_NOTE_REF, "show", sha], cwd=clone_dir, auth_entries=auth, check=False)
    if not note:
        raise CanaryError("org-rules canary commit did not get a promptpacket note from the installed hooks")
    if ORG_RAW_HIGH in note or ORG_RAW_LOW in note:
        raise CanaryError("org-rules canary note contains a raw synthetic org token marker (redaction missed)")
    if ORG_REDACTED_TOKEN not in note:
        raise CanaryError("org-rules canary note lacks [REDACTED:token] from the org-only rule")

    run_bad_pin_scenario(state, org)
    emit("canary: org-rules bad-pin scenario: loud warning present (ORG REDACTION RULES ARE NOT IN FORCE)")

    state.org_expected = True
    push_branch_and_notes(state)
    create_pr(state)
    poll_for_comment(state)


def run_bad_pin_scenario(state, org):
    settings = state.settings
    bad_root = os.path.join(state.workdir, "badpin")
    clone_target(settings, state.workdir, bad_root, state.auth)
    bad_commit = "0" * 40
    write_promptpacket_config_preserving(bad_root, org, bad_commit=bad_commit)
    org_auth = org_auth_entries(org.source, org.token)
    code, stdout, stderr = run_init_in_clone(settings, bad_root, org_auth)
    combined = stdout + "\n" + stderr
    if code != 0:
        raise CanaryError(
            "promptpacket init in the bad-pin scenario must stay warn-only exit 0, got exit %d" % code
        )
    if "ORG REDACTION RULES ARE NOT IN FORCE" not in combined:
        raise CanaryError(
            "promptpacket init in the bad-pin scenario did not warn loudly (ORG REDACTION RULES ARE NOT IN FORCE missing)"
        )
    common = git_dir_absolute(bad_root, state.auth)
    for name in ("org-rules.json", "org-rules.meta.json"):
        if os.path.exists(os.path.join(common, "promptpacket", name)):
            raise CanaryError("bad-pin scenario installed an org rules cache entry despite the stale pin")


def scenario_basic(state):
    auth = state.auth
    clone_dir = state.clone_dir
    write_file(
        os.path.join(clone_dir, "canary-fixture.txt"),
        "Synthetic fake canary fixture for promptpacket integration testing (never real data).\n",
    )
    sha = stage_and_commit(
        clone_dir,
        auth,
        ["canary-fixture.txt"],
        "Synthetic canary fixture commit",
    )
    state.created_commits.append(sha)
    prompt = (
        "Synthetic fake canary prompt: confirm the review table renders [REDACTED:api-key] "
        "for the synthetic fixture (never real data)."
    )
    note_file = os.path.join(state.workdir, "canary-note.json")
    write_file(note_file, encode_note([synthetic_entry(prompt)]))
    run_git(["notes", "--ref", GIT_NOTE_REF, "add", "-F", note_file, sha], cwd=clone_dir, auth_entries=auth)
    push_branch_and_notes(state)
    create_pr(state)
    poll_for_comment(state)


def push_branch_and_notes(state):
    settings = state.settings
    clone_dir = state.clone_dir
    auth = state.auth
    run_git(
        ["push", "-q", "origin", "refs/heads/%s:refs/heads/%s" % (state.branch, state.branch)],
        cwd=clone_dir,
        auth_entries=auth,
    )
    notes_exists = run_git(
        ["show-ref", "--verify", "--quiet", GIT_NOTE_REF], cwd=clone_dir, auth_entries=auth, check=False
    ).returncode == 0
    if notes_exists:
        run_git(
            ["push", "-q", "origin", "%s:%s" % (GIT_NOTE_REF, GIT_NOTE_REF)],
            cwd=clone_dir,
            auth_entries=auth,
        )


def create_pr(state):
    settings = state.settings
    title = "Synthetic canary PR (fake prompt fixture)"
    body = (
        "Synthetic canary fixture opened by promptpacket canary integration testing; "
        "safe to close and delete. Never real data."
    )
    if settings.forge == "github":
        payload = {"title": title, "body": body, "head": state.branch, "base": settings.base_branch}
        data = http_json(settings, "POST", github_repo_api(settings) + "/pulls", payload)
        number = data.get("number") if isinstance(data, dict) else None
        if not isinstance(number, int):
            raise CanaryError("GitHub API did not return a pull request number")
        state.pr_id = number
        return
    payload = {
        "sourceRefName": "refs/heads/" + state.branch,
        "targetRefName": "refs/heads/" + settings.base_branch,
        "title": title,
        "description": body,
    }
    data = http_json(
        settings,
        "POST",
        ado_repo_api(settings) + "/pullRequests?api-version=7.1",
        payload,
    )
    number = data.get("pullRequestId") if isinstance(data, dict) else None
    if isinstance(number, str) and number.isdigit():
        number = int(number)
    if not isinstance(number, int):
        raise CanaryError("Azure DevOps API did not return a pull request id")
    state.pr_id = number


def github_marker_comments(settings, pr_number):
    comments = []
    page = 1
    while True:
        url = "%s/issues/%d/comments?per_page=100&page=%d" % (github_repo_api(settings), pr_number, page)
        batch = http_json(settings, "GET", url)
        if not isinstance(batch, list):
            raise CanaryError("GitHub API returned a non-list when listing PR comments")
        comments.extend(batch)
        if len(batch) < 100:
            break
        page += 1
    matches = []
    for comment in comments:
        body = (comment or {}).get("body") or ""
        if MARKER in body:
            matches.append(body)
    return matches


def ado_marker_comments(settings, pr_id):
    threads = []
    continuation = ""
    while True:
        url = "%s/pullRequests/%d/threads?api-version=7.1" % (ado_repo_api(settings), pr_id)
        if continuation:
            url += "&continuationToken=" + urllib.parse.quote(continuation, safe="")
        data = http_json(settings, "GET", url)
        if not isinstance(data, dict):
            raise CanaryError("Azure DevOps API returned an unexpected threads response")
        threads.extend(data.get("value") or [])
        continuation = data.get("continuationToken") or ""
        if not continuation:
            break
    matches = []
    for thread in threads:
        if (thread or {}).get("isDeleted"):
            continue
        for comment in (thread or {}).get("comments") or []:
            if (comment or {}).get("isDeleted"):
                continue
            content = (comment or {}).get("content") or ""
            if MARKER in content:
                matches.append(content)
    return matches


def verify_pr_comment(body, org_expected):
    required = [
        MARKER,
        "# promptpacket review table",
        "Log state: **present**",
        CONVERSATION_LABEL,
        MODEL_LABEL,
    ]
    for want in required:
        if want not in body:
            raise CanaryError("PR comment assertion failed: missing required content %r" % want)
    for unwanted in ("Acceptance criteria", "## Findings", "## Verdict", "No verdict"):
        if unwanted in body:
            raise CanaryError("PR comment assertion failed: table-only comment contains %r" % unwanted)
    if org_expected:
        # Markdown rendering escapes table-cell brackets, so accept the raw
        # placeholder or its escaped rendered form (\[REDACTED:token\]).
        if ORG_REDACTED_TOKEN not in body and "\\[REDACTED:token\\]" not in body:
            raise CanaryError("PR comment assertion failed: missing redacted org token placeholder")
        if ORG_RAW_HIGH in body or ORG_RAW_LOW in body:
            raise CanaryError("PR comment assertion failed: unredacted synthetic org token marker present")
    if ORG_RAW_LOW in body:
        raise CanaryError("PR comment assertion failed: unredacted synthetic org token marker present")


def poll_for_comment(state):
    settings = state.settings
    deadline = time.monotonic() + settings.poll_timeout
    while True:
        if settings.forge == "github":
            matches = github_marker_comments(settings, state.pr_id)
        else:
            matches = ado_marker_comments(settings, state.pr_id)
        if len(matches) > 1:
            raise CanaryError(
                "PR comment assertion failed: expected exactly one comment with the promptpacket marker, found %d"
                % len(matches)
            )
        if len(matches) == 1:
            verify_pr_comment(matches[0], state.org_expected)
            return
        if time.monotonic() >= deadline:
            raise CanaryError("timed out waiting for the promptpacket PR comment marker")
        time.sleep(settings.poll_interval)


def cleanup(state):
    settings = state.settings
    errors = []
    auth = state.auth
    if state.skip_remote_cleanup:
        if state.workdir and os.path.isdir(state.workdir):
            try:
                rmtree_force(state.workdir)
            except Exception as exc:
                errors.append("removing temporary directory: " + sanitize(str(exc)))
        for err in errors:
            emit_err("canary: cleanup warning: " + sanitize(err))
        return errors
    if state.pr_id is not None:
        try:
            if settings.forge == "github":
                http_json(settings, "PATCH", "%s/pulls/%d" % (github_repo_api(settings), state.pr_id), {"state": "closed"})
            else:
                http_json(
                    settings,
                    "PATCH",
                    "%s/pullRequests/%d?api-version=7.1" % (ado_repo_api(settings), state.pr_id),
                    {"status": "abandoned"},
                )
        except Exception as exc:
            errors.append("closing pull request: " + sanitize(str(exc)))
    clone_dir = state.clone_dir
    if clone_dir and os.path.isdir(clone_dir):
        try:
            remote_notes_exists = remote_ref_exists(settings, clone_dir, auth, GIT_NOTE_REF)
        except Exception as exc:
            errors.append("checking remote notes ref during cleanup: " + sanitize(str(exc)))
            remote_notes_exists = False
        if remote_notes_exists:
            try:
                fetch_remote_notes(settings, clone_dir, auth)
            except Exception as exc:
                errors.append("fetching remote notes for cleanup: " + sanitize(str(exc)))
        for sha in state.created_commits:
            try:
                listed = run_git(
                    ["notes", "--ref", GIT_NOTE_REF, "list", sha], cwd=clone_dir, auth_entries=auth, check=False
                )
                if listed.returncode == 0 and listed.stdout.strip():
                    removed = run_git(
                        ["notes", "--ref", GIT_NOTE_REF, "remove", sha], cwd=clone_dir, auth_entries=auth, check=False
                    )
                    if removed.returncode != 0:
                        errors.append("removing canary commit note")
            except Exception as exc:
                errors.append("removing canary commit note: " + sanitize(str(exc)))
        try:
            local_notes_exists = run_git(
                ["show-ref", "--verify", "--quiet", GIT_NOTE_REF], cwd=clone_dir, auth_entries=auth, check=False
            ).returncode == 0
            if local_notes_exists:
                listed_all = run_git(
                    ["notes", "--ref", GIT_NOTE_REF, "list"], cwd=clone_dir, auth_entries=auth, check=False
                )
                if listed_all.returncode != 0:
                    errors.append("listing notes ref during cleanup")
                elif not listed_all.stdout.strip():
                    run_git(["update-ref", "-d", GIT_NOTE_REF], cwd=clone_dir, auth_entries=auth, check=False)
                    if remote_notes_exists:
                        pushed = run_git(
                            ["push", "-q", "origin", ":" + GIT_NOTE_REF], cwd=clone_dir, auth_entries=auth, check=False
                        )
                        if pushed.returncode != 0:
                            errors.append("deleting remote notes ref during cleanup")
                elif remote_notes_exists:
                    pushed = run_git(
                        ["push", "-q", "origin", "%s:%s" % (GIT_NOTE_REF, GIT_NOTE_REF)],
                        cwd=clone_dir,
                        auth_entries=auth,
                        check=False,
                    )
                    if pushed.returncode != 0:
                        errors.append("updating remote notes ref during cleanup")
        except Exception as exc:
            errors.append("cleaning notes ref: " + sanitize(str(exc)))
        if state.branch:
            try:
                if remote_ref_exists(settings, clone_dir, auth, "refs/heads/" + state.branch):
                    deleted = run_git(
                        ["push", "-q", "origin", ":refs/heads/" + state.branch],
                        cwd=clone_dir,
                        auth_entries=auth,
                        check=False,
                    )
                    if deleted.returncode != 0:
                        errors.append("deleting remote canary branch")
            except Exception as exc:
                errors.append("deleting remote canary branch: " + sanitize(str(exc)))
    if state.workdir and os.path.isdir(state.workdir):
        try:
            rmtree_force(state.workdir)
        except Exception as exc:
            errors.append("removing temporary directory: " + sanitize(str(exc)))
    for err in errors:
        emit_err("canary: cleanup warning: " + sanitize(err))
    return errors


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


def run_canary(settings):
    preflight(settings)
    workdir = tempfile.mkdtemp(prefix="promptpacket-canary-")
    state = State(settings, workdir)
    cleanup_errors = []
    try:
        org, org_skip_reason = resolve_org_rules(settings, workdir)
        clone_dir = os.path.join(workdir, "repo")
        state.clone_dir = clone_dir
        clone_target(settings, workdir, clone_dir, state.auth)
        try:
            check_target_copy_drift(settings, clone_dir)
        except CanaryError:
            state.skip_remote_cleanup = True
            raise
        fetch_remote_notes(settings, clone_dir, state.auth)
        state.branch = make_branch_name(settings.forge)
        run_git(["checkout", "-q", "-b", state.branch], cwd=clone_dir, auth_entries=state.auth)
        if org is None:
            emit("canary: org-rules sub-scenario SKIPPED: " + org_skip_reason)
            scenario_basic(state)
        else:
            scenario_org(state, org)
    finally:
        cleanup_errors = cleanup(state)
    if cleanup_errors:
        raise CanaryError("cleanup failed after a successful canary run; see cleanup warnings above")


def main(argv):
    if argv and argv[0] == "git-credential":
        return credential_helper_main()
    if simulated_failure_requested():
        emit_err(SIMULATED_FAILURE_MESSAGE)
        write_summary(SIMULATED_FAILURE_MESSAGE)
        return 1
    try:
        settings = load_settings()
    except SkipCanary as exc:
        message = "CANARY SKIPPED: " + str(exc)
        emit(message)
        write_summary(message)
        return 0
    except ConfigError as exc:
        message = "canary: error: " + sanitize(exc.message)
        emit_err(message)
        write_summary(message)
        return exc.exit_code
    try:
        run_canary(settings)
    except CanaryError as exc:
        if exc.exit_code == 2:
            message = "canary: error: " + sanitize(exc.message)
        elif exc.exit_code == 3:
            message = "canary: CREDENTIAL ERROR: " + sanitize(exc.message)
        else:
            message = "canary: FAIL: " + sanitize(exc.message)
        emit_err(message)
        write_summary(message)
        return exc.exit_code
    except Exception as exc:  # never dump a traceback that might include local env values
        message = "canary: FAIL: unexpected error: " + sanitize(str(exc))
        emit_err(message)
        write_summary(message)
        return 1
    message = "canary: PASS: %s canary completed cleanly" % settings.forge
    emit(message)
    write_summary(message)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
