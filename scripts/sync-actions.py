import copy
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

from ruamel.yaml import YAML, YAMLError


STATE = Path(".github/siphon")
NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9_-]*")
COMPANIONS = {"claude-replies": {"scripts/review-replies.sh": ".github/scripts/review-replies.sh"}}
RESERVED = {"siphon-pool", "all", "none"}
MISSING = object()


class Conflict(Exception):
    pass


def git(*args, check=True):
    return subprocess.run(["git", *args], text=True, capture_output=True, check=check)


def safe_path(path):
    path = Path(path)
    if path.is_absolute() or ".." in path.parts:
        raise ValueError(f"Unsafe path: {path}")
    for part in (path, *path.parents):
        if part.is_symlink():
            raise ValueError(f"Symlinked sync path: {part}")
    if path.exists() and not path.is_file():
        raise ValueError(f"Expected a regular file: {path}")
    return path


def read_file(path):
    path = safe_path(path)
    if path.exists():
        return {"text": path.read_bytes().decode("utf-8"), "executable": bool(path.stat().st_mode & 0o111)}
    return None


def render_json(data):
    return json.dumps(data, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


def write_file(path, value):
    path = safe_path(path)
    if value is None:
        path.unlink(missing_ok=True)
    else:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(value["text"].encode())
        path.chmod(0o755 if value["executable"] else 0o644)


def json_file(data):
    return {"text": render_json(data), "executable": False}


def paths_for(name):
    return {f"{name}.yml": f".github/workflows/{name}.yml", **COMPANIONS.get(name, {})}


def load_baselines():
    baselines = {}
    directory = STATE / "baselines"
    safe_path(directory / ".check")
    for path in directory.glob("*.json"):
        name = path.stem
        if not NAME.fullmatch(name) or name in RESERVED:
            raise ValueError(f"Invalid baseline name: {name}")
        record = json.loads(read_file(path)["text"])
        files = record["files"]
        if record["version"] != 1 or set(files) - set(paths_for(name).values()):
            raise ValueError(f"Invalid baseline: {path}")
        for value in files.values():
            if type(value["text"]) is not str or type(value["executable"]) is not bool:
                raise ValueError(f"Invalid file snapshot: {path}")
        baselines[name] = files
    return baselines


def load_config(path):
    file = read_file(path)
    if file is None:
        raise ValueError(
            f"Config file '{path}' not found. Copy config/siphon-config.yml from siphon-action-pool "
            f"to '{path}' in your repository root."
        )
    try:
        data = YAML(typ="safe").load(file["text"])
    except YAMLError as exc:
        raise ValueError(f"Invalid YAML in {path}: {exc}") from None
    if not isinstance(data, dict) or "actions" not in data:
        raise ValueError(f"Config file '{path}' must be a YAML mapping with an 'actions' key.")
    actions = data["actions"]
    if isinstance(actions, str):
        return actions
    if isinstance(actions, list) and all(isinstance(item, str) for item in actions):
        return " ".join(actions)
    raise ValueError(f"'actions' in '{path}' must be a list of action names or a string ('all', 'none', or names).")


def selection(raw, available, tracked):
    names = {re.sub(r"\.ya?ml$", "", word) for word in re.split(r"[\s,]+", raw.strip()) if word}
    if names == {"all"}:
        return available
    if names == {"none"}:
        return set()
    invalid = names - available - tracked
    if not names or invalid or any(not NAME.fullmatch(name) for name in names):
        raise ValueError(f"Invalid actions selection: {', '.join(sorted(invalid)) or raw!r}. "
                         f"Available: {', '.join(sorted(available))}")
    return names


def same(a, b):
    if isinstance(a, dict) and isinstance(b, dict):
        return a.keys() == b.keys() and all(same(a[k], b[k]) for k in a)
    if isinstance(a, list) and isinstance(b, list):
        return len(a) == len(b) and all(same(x, y) for x, y in zip(a, b))
    return a == b and (not isinstance(a, bool) or isinstance(b, bool)) and (
        not isinstance(b, bool) or isinstance(a, bool)
    )


def configured(path, base, local, upstream, upstream_parent, base_parent):
    def kind(value):
        return next((scalar for scalar in (str, bool, int, float) if isinstance(value, scalar)), None)

    if kind(local) is None or not kind(base) is kind(local) is kind(upstream):
        return False
    if len(path) >= 2 and path[-2] in {"env", "with"}:
        return True
    if (
        len(path) == 5 and path[0] == "on" and path[1] in {"workflow_dispatch", "workflow_call"}
        and path[2] == "inputs" and path[-1] == "default"
    ):
        return (
            same(base_parent.get("type"), upstream_parent.get("type"))
            and ("options" not in upstream_parent or local in upstream_parent["options"])
        )
    return False


def append_steps(before, current, new):
    def identity(step):
        if isinstance(step, dict):
            return step.get("id") or step.get("name")
        return None

    if len(new) <= len(before) or not same(new[:len(before)], before):
        return None
    added = new[len(before):]
    ids = [identity(step) for step in added]
    if not all(isinstance(item, str) for item in ids) or len(set(ids)) != len(ids):
        return None
    if any(identity(step) in ids for step in current):
        return None
    result = copy.deepcopy(current)
    result.extend(copy.deepcopy(added))
    return result


def merge_mapping(base, local, upstream, path=()):
    if (
        len(path) == 4 and path[0] == "on" and path[1] in {"workflow_dispatch", "workflow_call"}
        and path[2] == "inputs" and "default" in local
        and not same(local["default"], base.get("default", MISSING))
        and (not same(base.get("type"), upstream.get("type"))
             or ("options" in upstream and local["default"] not in upstream["options"]))
    ):
        raise Conflict(f"Local default is no longer compatible at {'.'.join(map(str, path))}")
    result = copy.deepcopy(local)
    for key in dict.fromkeys([*base, *local, *upstream]):
        before, current, new = (mapping.get(key, MISSING) for mapping in (base, local, upstream))
        child = (*path, key)
        if same(current, new) or same(before, new):
            continue
        if same(before, current):
            if new is MISSING:
                result.pop(key, None)
            else:
                result[key] = copy.deepcopy(new)
                if key not in local and upstream.ca.items.get(key):
                    result.ca.items[key] = copy.deepcopy(upstream.ca.items[key])
        elif configured(child, before, current, new, upstream, base):
            continue
        elif all(isinstance(item, dict) for item in (before, current, new)):
            result[key] = merge_mapping(before, current, new, child)
        elif (len(child) == 3 and child[0] == "jobs" and key == "steps"
              and all(isinstance(item, list) for item in (before, current, new))
              and (steps := append_steps(before, current, new)) is not None):
            result[key] = steps
        else:
            raise Conflict(f"Overlapping change at {'.'.join(map(str, child))}")
    return result


def text_merge(base, local, upstream, ours=False):
    with tempfile.TemporaryDirectory() as directory:
        files = [Path(directory) / name for name in ("local", "base", "upstream")]
        for file, value in zip(files, (local, base, upstream)):
            file.write_bytes(value.encode())
        cmd = ["git", "merge-file", "-p", *(["--ours"] if ours else []), *map(str, files)]
        result = subprocess.run(cmd, capture_output=True)
        if result.returncode < 0 or result.stderr:
            raise ValueError("git merge-file failed")
        return result.stdout.decode() if result.returncode == 0 else None


def yaml_document(text):
    parser = YAML()
    parser.preserve_quotes = True
    doc = parser.load(text)
    if not isinstance(doc, dict) or not isinstance(doc.get("on"), (dict, list, str)) or not isinstance(doc.get("jobs"), dict):
        raise ValueError("Expected a workflow with on and jobs")
    return parser, doc


def workflow_merge(base, local, upstream):
    parser, current = yaml_document(local)
    before = yaml_document(base)[1]
    new = yaml_document(upstream)[1]
    expected = merge_mapping(before, current, new)
    # A textual merge keeps comments and formatting intact when its structure matches.
    textual = text_merge(base, local, upstream)
    if textual is not None:
        try:
            if same(expected, yaml_document(textual)[1]):
                return textual
        except (ValueError, YAMLError):
            pass
    output = io.StringIO()
    parser.dump(expected, output)
    return output.getvalue()


def merge_file(path, base, local, upstream):
    if local == upstream or base == upstream:
        return local
    if base == local:
        return upstream
    if None in (base, local, upstream):
        raise Conflict("Independent addition, deletion, or pre-existing customization")
    try:
        if path.startswith(".github/workflows/"):
            text = workflow_merge(base["text"], local["text"], upstream["text"])
        else:
            text = text_merge(base["text"], local["text"], upstream["text"])
    except (ValueError, YAMLError) as exc:
        raise Conflict(f"Could not safely merge: {exc}") from exc
    if text is None:
        raise Conflict("Overlapping edits")
    executable = upstream["executable"] if local["executable"] == base["executable"] else local["executable"]
    return {"text": text, "executable": executable}


def propose(templates, requested):
    if not templates.is_dir():
        raise ValueError("Could not locate the pool's templates")
    baselines = load_baselines()
    available = {p.stem for p in templates.glob("*.yml") if NAME.fullmatch(p.stem)} - RESERVED
    selected = selection(requested, available, set(baselines))
    changes, reviews = {}, {}
    for name in sorted(selected | baselines.keys()):
        paths = paths_for(name)
        baseline = baselines.get(name, {})
        state_path = STATE / "baselines" / f"{name}.json"
        review_path = STATE / "review" / f"{name}.json"
        desired = {}
        if name in selected and name in available:
            for src, dst in paths.items():
                source = templates / src
                if source.is_file():
                    desired[dst] = {"text": source.read_bytes().decode("utf-8"), "executable": src != f"{name}.yml"}
        elif name not in baselines:
            continue
        # Deselection must not touch a companion that was never owned.
        targets = sorted(baseline.keys() | desired.keys())
        local = {path: content for path in targets if (content := read_file(path)) is not None}
        errors, candidate = {}, {}
        for path in targets:
            before, current, upstream = (files.get(path) for files in (baseline, local, desired))
            try:
                value = merge_file(path, before, current, upstream)
                if value is not None and value != current:
                    if path.startswith(".github/workflows/"):
                        yaml_document(value["text"])
                    elif value["executable"]:
                        if subprocess.run(["bash", "-n"], input=value["text"], text=True, capture_output=True).returncode:
                            raise Conflict("Companion script did not pass Bash syntax validation")
                candidate[path] = value
            except (Conflict, ValueError, YAMLError) as exc:
                errors[path] = str(exc)
                if None not in (before, current, upstream):
                    candidate[path] = {
                        **current,
                        "text": text_merge(before["text"], current["text"], upstream["text"], ours=True),
                    }
                else:
                    candidate[path] = current
        workflow = candidate.get(f".github/workflows/{name}.yml")
        for script in COMPANIONS.get(name, {}).values():
            if workflow and script in workflow["text"]:
                companion = candidate[script] if script in candidate else read_file(script)
                if companion is None:
                    errors[script] = "The updated workflow still references a missing companion script"
        record = {"version": 1, "files": desired} if desired else None
        if errors:
            report = json_file({
                "conflicts": errors, "base": baseline, "local": local,
                "candidate": candidate, "next_baseline": record,
            })
            if read_file(review_path) != report:
                reviews[review_path] = report
            print(f"{name}: needs review ({', '.join(errors)})", flush=True)
            continue
        for path, value in candidate.items():
            if value != local.get(path):
                changes[Path(path)] = value
        new_state = json_file(record) if record is not None else None
        if read_file(state_path) != new_state:
            changes[state_path] = new_state
        if read_file(review_path) is not None:
            changes[review_path] = None
    return changes, reviews


def commit(files, message):
    for path, value in files.items():
        write_file(path, value)
    git("add", "-A", "--", *map(str, files))
    git("-c", "user.name=github-actions[bot]",
        "-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com",
        "commit", "-m", message)


def review_pr(branch, changes, reviews):
    token = os.getenv("GH_TOKEN")
    repo = os.getenv("GITHUB_REPOSITORY")
    if not token or not repo:
        raise ValueError("Review requires the action's token input and GITHUB_REPOSITORY")
    fingerprint = render_json({str(path): value for path, value in (changes | reviews).items()})
    head = "siphon/review-" + hashlib.sha256(fingerprint.encode()).hexdigest()[:24]
    gh = ["gh", "pr"]
    existing = subprocess.check_output(
        [*gh, "list", "--repo", repo, "--head", head, "--base", branch, "--json", "url"],
        text=True,
    )
    if prs := json.loads(existing):
        print(f"Sync review: {prs[0]['url']}")
        return
    ref = f"refs/heads/{head}"
    if reviews:
        commit(reviews, "Record Siphon sync changes that need review")
    remote = git("ls-remote", "--exit-code", "origin", ref, check=False)
    if remote.returncode == 2:
        git("push", "origin", f"HEAD:{ref}")
    elif remote.returncode == 0:
        # Recover from a push that succeeded before PR creation failed, without rewriting the branch.
        git("fetch", "--no-tags", "origin", ref)
        if git("diff", "--quiet", "HEAD", "FETCH_HEAD", check=False).returncode:
            raise ValueError(f"Cannot reuse {head}: it contains different changes")
    else:
        raise ValueError(f"Could not check {head} on origin")
    body = (
        "Siphon could not apply all changes automatically. Review the diff and any JSON reports under "
        "`.github/siphon/review/`. The reports contain an inert best-effort candidate, not live workflow edits.\n\n"
        "Resolve the listed files on this branch. For each resolved report, save `next_baseline` as "
        "`.github/siphon/baselines/<name>.json` (delete that baseline if `next_baseline` is `null`) "
        "and remove the report before merging."
    )
    subprocess.run([*gh, "create", "--repo", repo, "--head", head, "--base", branch,
                    "--title", "Review Siphon workflow sync", "--body", body], check=True)


def main():
    branch = os.environ["DEFAULT_BRANCH"]
    if (not branch or os.getenv("GITHUB_REF") != f"refs/heads/{branch}"
            or git("check-ref-format", f"refs/heads/{branch}", check=False).returncode):
        raise ValueError("Run Siphon on the repository's default branch")
    if git("status", "--porcelain").stdout:
        raise ValueError("Siphon needs a clean checkout")
    remote = git("ls-remote", "--exit-code", "origin", f"refs/heads/{branch}").stdout.split()
    if not remote or remote[0] != git("rev-parse", "HEAD").stdout.strip():
        raise ValueError("Checkout does not match origin's default branch; rerun with a fresh checkout")
    requested = os.getenv("ACTIONS_LIST", "").strip()
    if not requested:
        requested = load_config(os.getenv("CONFIG_PATH") or "siphon-config.yml")
    changes, reviews = propose(Path(os.environ["ACTION_PATH"]) / "templates", requested)
    if changes:
        commit(changes, "Sync workflows from Siphon Action Pool")
        push = git("push", "origin", f"HEAD:refs/heads/{branch}", check=False)
        if push.returncode:
            if not re.search(r"GH006|GH013|protected branch", push.stderr, re.IGNORECASE):
                raise ValueError(f"Could not push sync changes:\n{push.stderr}")
            review_pr(branch, changes, reviews)
            return
        print(f"Synced {len(changes)} managed paths to {branch}.", flush=True)
    if reviews:
        review_pr(branch, {}, reviews)
    elif not changes:
        print("No new sync changes.")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as exc:
        message = exc.stderr if isinstance(exc, subprocess.CalledProcessError) and exc.stderr else str(exc)
        raise SystemExit(f"Siphon: {message}") from None
