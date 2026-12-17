#!/usr/bin/env python3
"""Automate the chat-relay image/manifest pin cycle.

Pipeline (all mutations require --yes; --dry-run never writes):
  1. Read the latest successful `publish` run on chat-relay main and parse its image digest.
  2. Update deploy/kustomization.yaml on a branch, open a PR, wait for checks and squash-merge.
  3. Wait for `artifact` on the new main commit and parse the immutable sha-<commit> artifact digest.
  4. Update k8s-platform clusters/prod/flux/oci-chat-relay.yaml on a branch, open a PR,
     wait for policy checks, and enqueue it in the merge queue.

Requires gh CLI authenticated with access to both repositories. No secrets are stored here.
"""
from __future__ import annotations

import argparse
import base64
import json
import re
import subprocess
import sys
import time

ANSI = re.compile(r"\x1b\[[0-9;]*m")


def run(args: list[str], *, check: bool = True, timeout: int = 120) -> subprocess.CompletedProcess:
    proc = subprocess.run(args, capture_output=True, text=True, timeout=timeout)
    if check and proc.returncode != 0:
        raise RuntimeError(f"{' '.join(args)} failed: {proc.stderr.strip() or proc.stdout.strip()}")
    return proc


def api(path: str, method: str = "GET", body: dict | None = None, jq: str | None = None) -> object:
    args = ["gh", "api", "-X", method, path]
    if body is not None:
        args += ["--input", "-"]
    if jq:
        args += ["--jq", jq]
    proc = subprocess.run(args, input=json.dumps(body) if body is not None else None,
                          capture_output=True, text=True, timeout=120)
    if proc.returncode != 0:
        raise RuntimeError(f"gh api {method} {path}: {proc.stderr.strip() or proc.stdout.strip()}")
    out = proc.stdout.strip()
    if jq or not out:
        return out
    return json.loads(out)


def base64_file(repo: str, path: str, ref: str = "main") -> str:
    raw = api(f"repos/{repo}/contents/{path}?ref={ref}", jq=".content")
    return base64.b64decode(raw).decode()


def update_file_on_branch(repo: str, branch: str, path: str, content: str, message: str) -> None:
    parent = api(f"repos/{repo}/git/ref/heads/main", jq=".object.sha")
    base_tree = api(f"repos/{repo}/git/commits/{parent}", jq=".tree.sha")
    blob = api(f"repos/{repo}/git/blobs", "POST", {
        "content": base64.b64encode(content.encode()).decode(),
        "encoding": "base64",
    }, jq=".sha")
    tree = api(f"repos/{repo}/git/trees", "POST", {
        "base_tree": base_tree,
        "tree": [{"path": path, "mode": "100644", "type": "blob", "sha": blob}],
    }, jq=".sha")
    commit = api(f"repos/{repo}/git/commits", "POST", {
        "message": message, "tree": tree, "parents": [parent],
    }, jq=".sha")
    existing = subprocess.run(["gh", "api", f"repos/{repo}/git/ref/heads/{branch}"],
                              capture_output=True, text=True)
    if existing.returncode == 0:
        api(f"repos/{repo}/git/refs/heads/{branch}", "PATCH", {"sha": commit, "force": True})
    else:
        api(f"repos/{repo}/git/refs", "POST", {"ref": f"refs/heads/{branch}", "sha": commit})


def open_or_get_pr(repo: str, branch: str, title: str, body: str) -> int:
    existing = run(["gh", "pr", "list", "--repo", repo, "--head", branch,
                    "--json", "number", "--jq", ".[0].number"]).stdout.strip()
    if existing and existing != "null":
        return int(existing)
    url = run(["gh", "pr", "create", "--repo", repo, "--base", "main", "--head", branch,
               "--title", title, "--body", body]).stdout.strip()
    return int(url.rsplit("/", 1)[-1])


def wait_checks(repo: str, pr: int, timeout: int = 1800) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        out = run(["gh", "pr", "checks", str(pr), "--repo", repo], check=False).stdout
        if "fail" in out or "X " in out:
            raise RuntimeError(f"{repo} PR #{pr} checks failed:\n{out}")
        if "pending" not in out and "in_progress" not in out and "queued" not in out and out.strip():
            return
        time.sleep(20)
    raise RuntimeError(f"{repo} PR #{pr} checks timed out")


def merge_app_pr(repo: str, pr: int) -> None:
    run(["gh", "pr", "merge", str(pr), "--repo", repo, "--squash", "--delete-branch"])


def find_run(repo: str, workflow: str, head_sha: str, timeout: int = 1800) -> int:
    deadline = time.time() + timeout
    while time.time() < deadline:
        runs = json.loads(run(["gh", "run", "list", "--repo", repo, "--workflow", workflow,
                               "--branch", "main", "--limit", "20", "--json",
                               "databaseId,headSha,status,conclusion"]).stdout)
        for item in runs:
            if item["headSha"] == head_sha and item["status"] == "completed":
                if item["conclusion"] != "success":
                    raise RuntimeError(f"{workflow} run {item['databaseId']} concluded {item['conclusion']}")
                return int(item["databaseId"])
        time.sleep(20)
    raise RuntimeError(f"{workflow} run for {head_sha} not completed in time")


def parse_image_digest(run_id: int, repo: str) -> str:
    log = ANSI.sub("", run(["gh", "run", "view", str(run_id), "--repo", repo, "--log"]).stdout)
    found = re.findall(r"digest:\s*(sha256:[0-9a-f]{64})", log)
    if not found:
        raise RuntimeError("could not find image digest in publish log")
    return found[-1]


def parse_artifact_digest(run_id: int, repo: str) -> str:
    log = ANSI.sub("", run(["gh", "run", "view", str(run_id), "--repo", repo, "--log"]).stdout)
    marker = re.search(r"pushing artifact to \S+:sha-[0-9a-f]+", log)
    if not marker:
        raise RuntimeError("could not find sha-<commit> artifact push in log")
    match = re.search(r"artifact successfully pushed to \S+@(sha256:[0-9a-f]{64})", log[marker.end():])
    if not match:
        raise RuntimeError("could not find sha-tagged artifact digest in log")
    return match.group(1)


def main() -> int:
    py = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    py.add_argument("--app-repo", default="link-seek/chat-relay")
    py.add_argument("--platform-repo", default="link-seek/k8s-platform")
    py.add_argument("--yes", action="store_true", help="actually create/merge PRs (default: dry-run)")
    py.add_argument("--dry-run", action="store_true", help="print plan without writing")
    py.add_argument("--app-only", action="store_true", help="stop after app pin PR is merged")
    py.add_argument("--image-digest", help="skip publish lookup and use this digest")
    py.add_argument("--artifact-digest", help="use this artifact digest instead of waiting for artifact")
    args = py.parse_args()
    write = args.yes and not args.dry_run

    latest = json.loads(run(["gh", "run", "list", "--repo", args.app_repo, "--workflow", "publish",
                             "--branch", "main", "--limit", "1", "--json",
                             "databaseId,headSha,status,conclusion"]).stdout)[0]
    image_digest = args.image_digest or parse_image_digest(int(latest["databaseId"]), args.app_repo)
    print(f"publish run: {latest['databaseId']} head={latest['headSha'][:12]} image={image_digest}")

    kust = base64_file(args.app_repo, "deploy/kustomization.yaml")
    if image_digest not in kust:
        new_kust, count = re.subn(r"digest:\s*sha256:[0-9a-f]{64}", f"digest: {image_digest}", kust)
        if count != 1:
            raise RuntimeError("expected exactly one image digest in deploy/kustomization.yaml")
        branch = f"auto-pin/image-{image_digest.split(':')[1][:8]}"
        print(f"app pin branch: {branch}")
        if write:
            update_file_on_branch(args.app_repo, branch, "deploy/kustomization.yaml", new_kust,
                                  f"deploy: pin image {image_digest[:19]}...")
            pr = open_or_get_pr(args.app_repo, branch, "deploy: pin latest image digest",
                                f"Automated pin of publish digest `{image_digest}`.")
            wait_checks(args.app_repo, pr)
            merge_app_pr(args.app_repo, pr)
            print(f"merged {args.app_repo} PR #{pr}")
        else:
            print("dry-run: would open/merge app pin PR")
    else:
        print("app pin already up to date")

    if args.app_only:
        return 0

    if args.artifact_digest:
        artifact_digest = args.artifact_digest
        print(f"artifact digest: {artifact_digest} (provided)")
    else:
        if not write:
            print("dry-run: would wait for artifact run and parse sha-tagged digest")
            return 0
        main_sha = api(f"repos/{args.app_repo}/git/ref/heads/main", jq=".object.sha")
        run_id = find_run(args.app_repo, "artifact", main_sha)
        artifact_digest = parse_artifact_digest(run_id, args.app_repo)
        print(f"artifact run: {run_id} digest={artifact_digest}")

    oci_path = "clusters/prod/flux/oci-chat-relay.yaml"
    oci = base64_file(args.platform_repo, oci_path)
    if artifact_digest not in oci:
        new_oci, count = re.subn(r"sha256:[0-9a-f]{64}", artifact_digest, oci)
        if count < 1:
            raise RuntimeError("expected a digest in oci-chat-relay.yaml")
        branch = f"auto-pin/chat-relay-{artifact_digest.split(':')[1][:8]}"
        print(f"platform pin branch: {branch}")
        if not write:
            print("dry-run: would open platform PR, wait policy and enqueue merge queue")
            return 0
        update_file_on_branch(args.platform_repo, branch, oci_path, new_oci,
                              f"flux(chat-relay): pin artifact {artifact_digest[:19]}...")
        pr = open_or_get_pr(args.platform_repo, branch, "flux(chat-relay): pin artifact digest",
                            f"Automated pin of chat-relay-manifests digest `{artifact_digest}`.")
        wait_checks(args.platform_repo, pr)
        node_id = api(f"repos/{args.platform_repo}/pulls/{pr}", jq=".node_id")
        api("graphql", "POST", {
            "query": "mutation($id:ID!){enqueuePullRequest(input:{pullRequestId:$id}){mergeQueueEntry{position state}}}",
            "variables": {"id": node_id},
        })
        print(f"enqueued {args.platform_repo} PR #{pr}")
    else:
        print("platform pin already up to date")
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as exc:  # noqa: BLE001 - operator-facing CLI
        print(f"error: {exc}", file=sys.stderr)
        raise SystemExit(1)
