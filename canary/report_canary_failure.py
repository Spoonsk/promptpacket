#!/usr/bin/env python3
"""Surface live canary failures in a single automated GitHub tracker issue.

Python 3 standard library only. Runs in the canary workflow's reporter job after
all canary jobs finish (``always()``) and talks to the GitHub REST API with the
workflow's built-in ``GITHUB_TOKEN``. It never prints or posts the token and
only ever writes value-free diagnostics (the per-job summary comes from
``canary/canary.py`` or ``canary/cli_matrix.py``, already redacted and
bounded).

Environment:
  GITHUB_TOKEN                       token with issues: write (never printed)
  GITHUB_REPOSITORY                  owner/repo of the main repository
  GITHUB_API_URL                     API base URL (default https://api.github.com)
  GITHUB_RUN_URL                     failing/green workflow run link (falls back to
                                     GITHUB_SERVER_URL/GITHUB_REPOSITORY/GITHUB_RUN_ID)
  GITHUB_CANARY_RESULT               needs.github-canary.result
  GITHUB_CANARY_SUMMARY              needs.github-canary.outputs.summary
  AZURE_DEVOPS_CANARY_RESULT         needs.azure-devops-canary.result
  AZURE_DEVOPS_CANARY_SUMMARY        needs.azure-devops-canary.outputs.summary
  GITHUB_CLI_FEATURE_CANARY_RESULT   needs.cli-feature-canary.result
  GITHUB_CLI_FEATURE_CANARY_SUMMARY  needs.cli-feature-canary.outputs.summary
"""

import base64
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

TRACKER_TITLE = "Live canary failing (automated tracker)"
TRACKER_MARKER = "<!-- promptpacket-canary-failure-tracker -->"
SUMMARY_MAX_LENGTH = 400
MAX_ISSUE_PAGES = 100

JOB_SPECS = (
    ("GITHUB_CANARY_RESULT", "GITHUB_CANARY_SUMMARY", "github-canary", "GitHub canary"),
    (
        "AZURE_DEVOPS_CANARY_RESULT",
        "AZURE_DEVOPS_CANARY_SUMMARY",
        "azure-devops-canary",
        "Azure DevOps canary",
    ),
    (
        "GITHUB_CLI_FEATURE_CANARY_RESULT",
        "GITHUB_CLI_FEATURE_CANARY_SUMMARY",
        "cli-feature-canary",
        "CLI feature canary",
    ),
)


class ReporterError(Exception):
    pass


def sanitize_text(text, token):
    result = "" if text is None else str(text)
    if token:
        result = result.replace(token, "[REDACTED]")
        try:
            encoded = base64.b64encode((":" + token).encode("utf-8")).decode("ascii")
            result = result.replace(encoded, "[REDACTED]")
        except Exception:
            pass
    return result


def clean_summary(text, token):
    line = sanitize_text(text, token)
    line = " ".join(line.split())
    if not line:
        return "(no canary summary available; an earlier build step may have failed - inspect the run log)"
    if len(line) > SUMMARY_MAX_LENGTH:
        line = line[: SUMMARY_MAX_LENGTH - 3] + "..."
    return line


def env_value(name, default=""):
    return (os.environ.get(name) or default).strip()


def run_url_from_env(repository):
    run_url = env_value("GITHUB_RUN_URL")
    if run_url:
        return run_url
    run_id = env_value("GITHUB_RUN_ID")
    server = env_value("GITHUB_SERVER_URL", "https://github.com")
    if run_id and repository:
        return "%s/%s/actions/runs/%s" % (server.rstrip("/"), repository, run_id)
    raise ReporterError("GITHUB_RUN_URL or GITHUB_RUN_ID is required")


def job_results():
    results = []
    for result_env, summary_env, job_id, display in JOB_SPECS:
        result = env_value(result_env).lower()
        summary = env_value(summary_env)
        results.append((job_id, display, result, summary))
    return results


def tracker_identified(issue):
    if not isinstance(issue, dict):
        return False
    if "pull_request" in issue:
        return False
    if (issue.get("title") or "") == TRACKER_TITLE:
        return True
    return TRACKER_MARKER in (issue.get("body") or "")


def build_failure_body(failing, run_url, token):
    lines = [
        TRACKER_MARKER,
        "",
        "# Live canary failing",
        "",
        "The **Canary** workflow reported failure on workflow run: " + run_url,
        "",
        "## Failing jobs",
        "",
    ]
    for job_id, display, result, raw_summary in failing:
        lines.append("- **%s** (`%s`) - result: `%s`" % (display, job_id, result))
        lines.append("  - Summary: " + clean_summary(raw_summary, token))
    lines.extend(
        [
            "",
            "## Failing run",
            "",
            "- Workflow run log: " + run_url,
            "",
            "## Recovery instructions",
            "",
            "1. Inspect the failed run log linked above and read the failing step output.",
            "2. If the summary reports `STALE CANARY TARGET`, refresh the canary target repository copies per [docs/canary.md](docs/canary.md) (Refreshing the canary target copies section) and refresh the pinned binaries together.",
            "3. If the summary reports `CREDENTIAL ERROR` (exit code 3), rotate the relevant `PROMPTPACKET_CANARY_*` repository secret or variable and re-run.",
            "4. If `cli-feature-canary` failed, inspect the value-free scenario line in the run log (no credentials or target repositories are involved; local bare remotes live in the runner temp directory and are removed).",
            "5. Re-run the **Canary** workflow manually (`workflow_dispatch`) or wait for the next scheduled nightly run.",
            "6. The next fully green canary run comments on this issue and closes it automatically.",
            "",
            "## Documentation",
            "",
            "- [docs/canary.md](docs/canary.md) - canary behaviour, target copy refresh procedure and failure tracking.",
            "",
        ]
    )
    return "\n".join(lines)


def build_recovery_comment(run_url):
    return (
        "The live canary is fully green again on workflow run: %s\n\n"
        "All three canary jobs succeeded, so this tracker is resolved and closed automatically. "
        "A future failing run reopens or recreates it. See docs/canary.md for details."
    ) % run_url


class GitHubAPI:
    def __init__(self, api_url, repository, token):
        parts = repository.split("/")
        if len(parts) != 2 or not parts[0] or not parts[1]:
            raise ReporterError("GITHUB_REPOSITORY must be owner/repo")
        owner, repo = parts
        self.base = api_url.rstrip("/")
        self.repo_path = "%s/repos/%s/%s" % (
            self.base,
            urllib.parse.quote(owner, safe=""),
            urllib.parse.quote(repo, safe=""),
        )
        self.token = token

    def request(self, method, url, payload=None):
        headers = {
            "Accept": "application/vnd.github+json",
            "Authorization": "Bearer " + self.token,
            "User-Agent": "promptpacket-canary-reporter",
            "X-GitHub-Api-Version": "2022-11-28",
        }
        data = None
        if payload is not None:
            data = json.dumps(payload).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(url, data=data, method=method, headers=headers)
        path_only = urllib.parse.urlparse(url).path
        try:
            with urllib.request.urlopen(req, timeout=30) as resp:
                raw = resp.read().decode("utf-8")
                if not raw.strip():
                    return {}
                try:
                    return json.loads(raw)
                except Exception:
                    raise ReporterError("GitHub API %s %s returned a non-JSON response" % (method, path_only))
        except urllib.error.HTTPError as err:
            if err.fp is not None:
                try:
                    err.read()
                except Exception:
                    pass
            raise ReporterError("GitHub API %s %s failed: HTTP %d" % (method, path_only, err.code))
        except urllib.error.URLError:
            raise ReporterError("GitHub API %s %s request failed" % (method, path_only))

    def list_issues(self):
        issues = []
        page = 1
        while True:
            if page > MAX_ISSUE_PAGES:
                raise ReporterError("GitHub API issue listing exceeded the page bound")
            url = "%s/issues?state=all&per_page=100&page=%d" % (self.repo_path, page)
            batch = self.request("GET", url)
            if not isinstance(batch, list):
                raise ReporterError("GitHub API returned a non-list when listing repository issues")
            issues.extend(batch)
            if len(batch) < 100:
                return issues
            page += 1

    def find_trackers(self, issues):
        return [issue for issue in issues if tracker_identified(issue)]

    def create_issue(self, title, body):
        return self.request("POST", self.repo_path + "/issues", {"title": title, "body": body})

    def update_issue(self, number, fields):
        return self.request(
            "PATCH",
            "%s/issues/%s" % (self.repo_path, urllib.parse.quote(str(number), safe="")),
            fields,
        )

    def add_comment(self, number, body):
        return self.request(
            "POST",
            "%s/issues/%s/comments" % (self.repo_path, urllib.parse.quote(str(number), safe="")),
            {"body": body},
        )


def main(argv=None):
    repository = env_value("GITHUB_REPOSITORY")
    token = env_value("GITHUB_TOKEN") or env_value("GH_TOKEN")
    api_url = env_value("GITHUB_API_URL", "https://api.github.com")
    if not repository or not token:
        raise ReporterError("GITHUB_REPOSITORY and GITHUB_TOKEN are required")
    run_url = run_url_from_env(repository)
    results = job_results()
    failing = [item for item in results if item[2] == "failure"]
    api = GitHubAPI(api_url, repository, token)

    if failing:
        body = build_failure_body(failing, run_url, token)
        trackers = api.find_trackers(api.list_issues())
        if not trackers:
            created = api.create_issue(TRACKER_TITLE, body)
            number = created.get("number") if isinstance(created, dict) else None
            print("canary failure tracker: created issue %s" % number)
            return 0
        tracker = trackers[0]
        number = tracker.get("number")
        fields = {"body": body}
        if str(tracker.get("state") or "").lower() != "open":
            fields["state"] = "open"
        api.update_issue(number, fields)
        print("canary failure tracker: updated issue %s" % number)
        return 0

    if all(item[2] == "success" for item in results):
        open_trackers = [
            tracker
            for tracker in api.find_trackers(api.list_issues())
            if str(tracker.get("state") or "").lower() == "open"
        ]
        if not open_trackers:
            print("canary failure tracker: no open tracker issue to resolve")
            return 0
        for tracker in open_trackers:
            number = tracker.get("number")
            api.add_comment(number, build_recovery_comment(run_url))
            api.update_issue(number, {"state": "closed", "state_reason": "completed"})
            print("canary failure tracker: commented on and closed issue %s" % number)
        return 0

    print("canary failure tracker: no-op (canary jobs neither failing nor all successful)")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except Exception as exc:
        token_value = env_value("GITHUB_TOKEN") or env_value("GH_TOKEN")
        detail = " ".join(sanitize_text(str(exc), token_value).split())
        if len(detail) > 300:
            detail = detail[:297] + "..."
        print("report-canary-failure: " + detail, file=sys.stderr)
        sys.exit(1)
