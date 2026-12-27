#!/usr/bin/env python3
"""Create or update the single promptreceipts PR comment on Azure DevOps.

Copy-and-own example, Python 3 standard library only. Credentials come from
the pipeline's own System.AccessToken (SYSTEM_ACCESSTOKEN); no server or
webhook auth.

Inputs:
  --extract-json PATH   output of `promptreceipts extract <range>`
  --body-file PATH      output of `promptreceipts review-table <range>`
Environment (populated from Azure Pipelines variables):
  SYSTEM_TEAMFOUNDATIONCOLLECTIONURI  collection URL (fallback SYSTEM_COLLECTIONURI)
  SYSTEM_TEAMPROJECTID / SYSTEM_TEAMPROJECT
  BUILD_REPOSITORY_ID / BUILD_REPOSITORY_NAME
  SYSTEM_PULLREQUEST_PULLREQUESTID    pull request id
  SYSTEM_ACCESSTOKEN                  OAuth token from $(System.AccessToken)
"""

import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

MARKER = "<!-- promptreceipts-pr-comment -->"

MISSING_NOTICE = (
    "**No prompt log attached** — no `refs/notes/promptreceipts` note exists for "
    "any commit in this PR range. This is an advisory finding, not a merge "
    "blocker: check that `promptreceipts init` and capture are working in the "
    "author's clone and that the notes ref was pushed."
)

EMPTY_NOTICE = (
    "**No prompt entries attached** — a `refs/notes/promptreceipts` note exists "
    "in this PR range but contains zero entries (empty prompt log). This is an "
    "advisory finding, not a merge blocker."
)

FOOTER = (
    "This comment is updated in place on new commits by the example "
    "promptreceipts pipeline (advisory only; never blocks a PR and never "
    "replaces code review)."
)


def build_comment(extract_state, table_markdown):
    """Compose the marked comment body: notice for missing/empty logs, then table."""
    parts = [MARKER, ""]
    if extract_state == "missing":
        parts.extend([MISSING_NOTICE, ""])
    elif extract_state == "empty":
        parts.extend([EMPTY_NOTICE, ""])
    parts.append(table_markdown.rstrip("\n"))
    parts.extend(["", FOOTER, ""])
    return "\n".join(parts)


def read_extract_state(path):
    with open(path, "r", encoding="utf-8") as handle:
        data = json.load(handle)
    state = data.get("state")
    if state not in ("present", "empty", "missing"):
        raise ValueError("extract JSON has an unexpected state: %r" % (state,))
    return state


class AzureDevOpsAPI:
    def __init__(self, collection_uri, project, repository, pull_request_id, token):
        collection = collection_uri.rstrip("/")
        self.base = "%s/%s/_apis/git/repositories/%s/pullRequests/%s" % (
            collection,
            urllib.parse.quote(project, safe=""),
            urllib.parse.quote(repository, safe=""),
            urllib.parse.quote(str(pull_request_id), safe=""),
        )
        self.token = token

    def request(self, method, url, payload=None):
        headers = {
            "Accept": "application/json",
            "Authorization": "Bearer %s" % self.token,
        }
        data = None
        if payload is not None:
            data = json.dumps(payload).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(url, data=data, method=method, headers=headers)
        try:
            with urllib.request.urlopen(req, timeout=30) as resp:
                raw = resp.read().decode("utf-8")
                return json.loads(raw) if raw.strip() else {}
        except urllib.error.HTTPError as err:
            body = err.read().decode("utf-8", "replace")[:300]
            raise RuntimeError(
                "Azure DevOps API %s %s failed: HTTP %s: %s"
                % (method, url, err.code, body)
            ) from None

    def list_threads(self):
        threads = []
        continuation = ""
        while True:
            url = "%s/threads?api-version=7.1" % self.base
            if continuation:
                url += "&continuationToken=" + urllib.parse.quote(continuation, safe="")
            data = self.request("GET", url)
            threads.extend(data.get("value") or [])
            continuation = data.get("continuationToken") or ""
            if not continuation:
                return threads

    def find_marker(self):
        matches = []
        for thread in self.list_threads():
            if thread.get("isDeleted"):
                continue
            for comment in thread.get("comments") or []:
                if comment.get("isDeleted"):
                    continue
                if MARKER in (comment.get("content") or ""):
                    matches.append((thread.get("id"), comment.get("id")))
        return matches

    def upsert(self, body):
        matches = self.find_marker()
        if len(matches) > 1:
            print(
                "Found %d comments with the promptreceipts marker; updating the first and leaving the others untouched."
                % len(matches)
            )
        if matches:
            thread_id, comment_id = matches[0]
            self.request(
                "PATCH",
                "%s/threads/%s/comments/%s?api-version=7.1" % (
                    self.base,
                    urllib.parse.quote(str(thread_id), safe=""),
                    urllib.parse.quote(str(comment_id), safe=""),
                ),
                {"content": body},
            )
            return "updated", "thread %s, comment %s" % (thread_id, comment_id)
        created = self.request(
            "POST",
            "%s/threads?api-version=7.1" % self.base,
            {
                "comments": [
                    {
                        "parentCommentId": 0,
                        "content": body,
                        "commentType": 1,
                    }
                ],
                "status": 1,
            },
        )
        thread_id = created.get("id")
        comments = created.get("comments") or []
        comment_id = comments[0].get("id") if comments else None
        return "created", "thread %s, comment %s" % (thread_id, comment_id)


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="Create or update the single marker-identified promptreceipts PR comment."
    )
    parser.add_argument("--extract-json", required=True, help="promptreceipts extract output file")
    parser.add_argument("--body-file", required=True, help="promptreceipts review-table markdown file")
    args = parser.parse_args(argv)

    collection_uri = (
        os.environ.get("SYSTEM_TEAMFOUNDATIONCOLLECTIONURI")
        or os.environ.get("SYSTEM_COLLECTIONURI")
        or ""
    ).strip()
    project = (os.environ.get("SYSTEM_TEAMPROJECTID") or os.environ.get("SYSTEM_TEAMPROJECT") or "").strip()
    repository = (os.environ.get("BUILD_REPOSITORY_ID") or os.environ.get("BUILD_REPOSITORY_NAME") or "").strip()
    pull_request_id = os.environ.get("SYSTEM_PULLREQUEST_PULLREQUESTID", "").strip()
    token = os.environ.get("SYSTEM_ACCESSTOKEN", "").strip()
    missing = [
        name
        for name, value in (
            ("SYSTEM_TEAMFOUNDATIONCOLLECTIONURI", collection_uri),
            ("SYSTEM_TEAMPROJECTID", project),
            ("BUILD_REPOSITORY_ID", repository),
            ("SYSTEM_PULLREQUEST_PULLREQUESTID", pull_request_id),
            ("SYSTEM_ACCESSTOKEN", token),
        )
        if not value
    ]
    if missing:
        parser.error("missing required environment variables: " + ", ".join(missing))
    if not pull_request_id.isdigit():
        parser.error("SYSTEM_PULLREQUEST_PULLREQUESTID must be numeric")

    state = read_extract_state(args.extract_json)
    with open(args.body_file, "r", encoding="utf-8") as handle:
        table = handle.read()
    body = build_comment(state, table)

    api = AzureDevOpsAPI(collection_uri, project, repository, pull_request_id, token)
    action, location = api.upsert(body)
    print("promptreceipts PR comment %s (%s)" % (action, location))
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except Exception as exc:
        print("upsert-pr-comment: %s" % exc, file=sys.stderr)
        sys.exit(1)
