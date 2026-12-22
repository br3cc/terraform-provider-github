"""One-session evidence for integrations/terraform-provider-github #3443. See README.md."""
import argparse
import getpass
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
import warnings

REVISION = "868467ead10a9a3d45a71d808ebb899db8326863"
TEST = "TestAccGithubOrganizationIpAllowListEntry"
SOURCE = Path(__file__).resolve().parent / "source"
PREFLIGHT = """query($login:String!){organization(login:$login){
  id viewerCanAdminister ipAllowListEnabledSetting ipAllowListEntries(first:1){totalCount}
}}"""
LOOKUP = "query($id:ID!$login:String!){organization(login: $login){id},node(id: $id){... on IpAllowListEntry{id,allowListValue,name,isActive,createdAt,updatedAt,owner{... on Organization{id}}}}}"
CREATE = "mutation($input:CreateIpAllowListEntryInput!){createIpAllowListEntry(input: $input){ipAllowListEntry{id,createdAt,updatedAt}}}"
UPDATE = "mutation($input:UpdateIpAllowListEntryInput!){updateIpAllowListEntry(input: $input){ipAllowListEntry{updatedAt}}}"
DELETE = "mutation($input:DeleteIpAllowListEntryInput!){deleteIpAllowListEntry(input: $input){clientMutationId}}"
FIRST, SECOND = "192.0.2.64/28", "198.51.100.64/28"


class Stop(Exception):
    pass


def secret(prompt):
    with warnings.catch_warnings():
        warnings.simplefilter("error", getpass.GetPassWarning)
        value = getpass.getpass(prompt).strip()
    if not value or any(c.isspace() for c in value):
        raise Stop("Expected a nonempty value without whitespace.")
    return value


def obj(x):
    return x if isinstance(x, dict) else {}


def shape(d, key):
    if key not in d:
        return "omitted"
    if d[key] is None:
        return "null"
    return {dict: "object", list: "array", str: "string"}.get(type(d[key]), "other")


def error_info(error, entry):
    e = obj(error)
    types = ("NOT_FOUND", "FORBIDDEN", "UNAUTHORIZED", "BAD_USER_INPUT", "UNPROCESSABLE",
             "RATE_LIMITED", "INTERNAL", "INSUFFICIENT_SCOPES", "RESOURCE_NOT_ACCESSIBLE")
    fields = ("node", "organization", "owner", "id", "name", "isActive", "allowListValue",
              "ipAllowListEntries", "ipAllowListEnabledSetting", "createIpAllowListEntry",
              "updateIpAllowListEntry", "deleteIpAllowListEntry", "ipAllowListEntry", "updatedAt", "createdAt")
    kind = e.get("type", obj(e.get("extensions")).get("code"))
    path = e.get("path")
    msg = e.get("message")
    expected = f"Could not resolve to a node with the global id of '{entry}'"
    match = "other"
    if entry and msg in (expected, expected + "."):
        match = "exact_with_period" if msg.endswith(".") else "exact"
    elif isinstance(msg, str) and msg.startswith("Could not resolve to a node"):
        match = "different_node_message"
    return {"type": kind if kind in types else "other", "message": match,
            "path": [p if p in fields else "other" for p in path] if isinstance(path, list) else None}


def post(host, token, query, variables):
    conn = http.client.HTTPSConnection("api." + host, timeout=25)
    try:
        conn.request("POST", "/graphql", json.dumps({"query": query, "variables": variables}),
                     {"User-Agent": "provider-3443-check", "Content-Type": "application/json",
                      "Authorization": "Bearer " + token})
        r = conn.getresponse()
        try:
            return r.status, json.loads(r.read())
        except (ValueError, UnicodeError):
            return r.status, None
    finally:
        conn.close()


class Probe:
    def __init__(self, args, token, report):
        self.args, self.token, self.report = args, token, report
        self.org_id = None

    def call(self, label, query, variables, entry=None, reader=None):
        row = {"step": label}
        self.report["observations"].append(row)
        print(label, flush=True)
        try:
            status, body = post(self.args.host, reader or self.token, query, variables)
        except (OSError, http.client.HTTPException) as e:
            row["transport_error"] = True
            raise Stop("Request failed locally (" + type(e).__name__ + ").") from None
        body = obj(body)
        data = obj(body.get("data"))
        errors = body.get("errors", [])
        row.update(http=status, data=shape(body, "data"), errors_field=shape(body, "errors"),
                   errors=[error_info(e, entry) for e in errors] if isinstance(errors, list) else [])
        ok = status == 200 and isinstance(body.get("data"), dict) and errors == []
        if query == LOOKUP:
            org = obj(data.get("organization")).get("id")
            node = obj(data.get("node"))
            row.update(organization=shape(data, "organization"), org_resolved=bool(org),
                       same_org=org == self.org_id if self.org_id else None, node=shape(data, "node"))
            if node:
                row.update(same_id=node.get("id") == entry, owner_matches=bool(org) and obj(node.get("owner")).get("id") == org,
                           inactive=node.get("isActive") is False, created_at=bool(node.get("createdAt")),
                           updated_at=bool(node.get("updatedAt")), name="empty" if node.get("name") == "" else shape(node, "name"))
        if not ok:
            print("  HTTP", status, "errors", [e["type"] for e in row["errors"]])
        return data, row, ok

    def preflight(self, label):
        data, row, ok = self.call(label, PREFLIGHT, {"login": self.args.org})
        org = obj(data.get("organization"))
        count = obj(org.get("ipAllowListEntries")).get("totalCount")
        row.update(org_resolved=bool(org.get("id")), can_administer=org.get("viewerCanAdminister") is True,
                   enforcement_disabled=org.get("ipAllowListEnabledSetting") == "DISABLED",
                   empty=type(count) is int and count == 0)
        safe = ok and row["org_resolved"] and row["can_administer"] and row["enforcement_disabled"] and row["empty"]
        if self.org_id and org.get("id") != self.org_id:
            raise Stop("Organization ID changed.")
        self.org_id = org.get("id")
        if self.args.sandbox and not safe:
            raise Stop("Sandbox check failed. Check privileges, disabled enforcement and an empty list. Do not relax policy.")
        return ok

    def lookup(self, label, entry, reader=None):
        return self.call(label, LOOKUP, {"login": self.args.org, "id": entry}, entry, reader)

    def check_live(self, label, entry, ip, name):
        data, row, ok = self.lookup(label, entry)
        node = obj(data.get("node"))
        row.update(ip_matches=node.get("allowListValue") == ip,
                   name_matches="name" in node and (node.get("name") == name or (name == "" and node.get("name") is None)))
        if not ok or not all(row.get(k) for k in ("same_org", "same_id", "owner_matches", "inactive", "ip_matches", "name_matches")):
            raise Stop("Live lookup differed from expected. Check the report and verify cleanup.")

    def sandbox(self, reader):
        name = "pr3443-" + secrets.token_hex(5)
        print("Local cleanup reference:", name, FIRST, SECOND, flush=True)
        entry = None
        try:
            data, row, ok = self.call("create_inactive", CREATE, {"input": {
                "ownerId": self.org_id, "allowListValue": FIRST, "name": name, "isActive": False}})
            created = obj(obj(data.get("createIpAllowListEntry")).get("ipAllowListEntry"))
            entry = created.get("id")
            row.update(id_received=bool(entry), created_at=bool(created.get("createdAt")), updated_at=bool(created.get("updatedAt")))
            if not ok or not isinstance(entry, str) or not entry:
                raise Stop("Creation was not confirmed. Inspect the sandbox before retrying.")
            self.check_live("live", entry, FIRST, name)
            if reader:
                self.lookup("alternate_reader_live", entry, reader)
                self.check_live("owner_recheck", entry, FIRST, name)
            for label, new_name in [("change_ip", name), ("rename_disabled", name + "-new"), ("clear_name", "")]:
                data, row, ok = self.call(label, UPDATE, {"input": {
                    "ipAllowListEntryId": entry, "allowListValue": SECOND, "name": new_name, "isActive": False}}, entry)
                updated = obj(obj(data.get("updateIpAllowListEntry")).get("ipAllowListEntry"))
                row["updated_at"] = bool(updated.get("updatedAt"))
                if not ok or not updated:
                    raise Stop("Update failed. See the corresponding report step.")
                self.check_live("after_" + label, entry, SECOND, new_name)
        finally:
            if isinstance(entry, str) and entry:
                data, row, ok = self.call("delete", DELETE, {"input": {"ipAllowListEntryId": entry}}, entry)
                row["payload"] = shape(data, "deleteIpAllowListEntry")
                start = time.monotonic()
                for delay in (0, 2, 10):
                    time.sleep(max(0, start + delay - time.monotonic()))
                    _, result, _ = self.lookup("deleted_" + str(delay) + "s", entry)
                    result["elapsed_seconds"] = round(time.monotonic() - start, 1)
                self.preflight("empty_after_delete")
                if not ok or row["payload"] != "object":
                    raise Stop("Deletion returned an unexpected response. Verify cleanup.")


def prepare(tmp, report):
    go, tf = shutil.which("go"), shutil.which("terraform")
    if not go or not tf or not SOURCE.is_dir():
        raise Stop("Acceptance requires the extracted source directory, Go 1.27+ and Terraform on PATH.")
    env = {k: v for k, v in os.environ.items() if not k.upper().startswith(("GH_", "GITHUB_", "TF_", "TERRAFORM_"))}
    config = tmp / "empty.tfrc"
    config.touch()
    env.update(GOWORK="off", CHECKPOINT_DISABLE="1", TF_ACC_TERRAFORM_PATH=str(Path(tf).resolve()),
               TF_CLI_CONFIG_FILE=str(config))
    for key, command in [("go", [go, "version"]), ("terraform", [tf, "version"])]:
        version = subprocess.check_output(command, cwd=SOURCE, env=env, text=True)
        match = re.search(r"\b(?:go|v)(\d+\.\d+(?:\.\d+)?)\b", version)
        if match:
            report[key] = match.group(1)
    binary = tmp / ("provider.test.exe" if os.name == "nt" else "provider.test")
    print("Compiling the provider test before requesting credentials...", flush=True)
    subprocess.run([go, "test", "-mod=readonly", "-c", "-o", str(binary), "./github"],
                   cwd=SOURCE, env=env, check=True)
    return binary, env


def acceptance(probe, binary, env):
    report, args = probe.report, probe.args
    env.update(TF_ACC="1", GH_TEST_AUTH_MODE="enterprise", GITHUB_OWNER=args.org,
               GITHUB_ENTERPRISE_SLUG=args.enterprise, GITHUB_TOKEN=probe.token,
               GITHUB_BASE_URL="https://api." + args.host + "/")
    print("Running", TEST, "with real, temporarily ACTIVE entries.", flush=True)
    report["acceptance"] = "started"
    try:
        run = subprocess.run([str(binary), "-test.run", "^" + TEST + "$", "-test.v",
                              "-test.count=1", "-test.timeout=15m"], cwd=SOURCE / "github",
                             env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")
        passed = run.returncode == 0 and "--- PASS: " + TEST + " (" in run.stdout
        skipped = "--- SKIP: " + TEST + " (" in run.stdout
        report["acceptance"] = "skipped" if skipped else "passed" if passed else "failed"
        if not passed:
            match = re.search(r"Step (\d{1,2})/7\b", run.stdout)
            if match:
                report["failed_step"] = int(match.group(1))
            print("Private test output follows. Do not share this log.")
            print(run.stdout.replace(probe.token, "[redacted]"))
            raise Stop("Acceptance did not pass.")
    finally:
        probe.preflight("empty_after_acceptance")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--org", required=True, help="Organization login")
    parser.add_argument("--host", default="github.com", help="github.com or SLUG.ghe.com")
    parser.add_argument("--credential", choices=["classic", "fine-grained", "app", "other"], default="other")
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument("--known-id", choices=["live", "deleted"], help="Prompt for a known entry node ID, read only")
    modes.add_argument("--sandbox", action="store_true", help="Create, edit and delete an inactive test entry")
    parser.add_argument("--compare-reader", action="store_true", help="Also query a live entry with a second token")
    parser.add_argument("--enterprise", help="Also run the real Terraform test with active entries. Supply enterprise slug")
    args = parser.parse_args()
    if not re.fullmatch(r"github\.com|[a-z0-9][a-z0-9-]{0,61}\.ghe\.com", args.host):
        parser.error("Expected github.com or SLUG.ghe.com")
    if args.enterprise and not args.sandbox:
        parser.error("--enterprise requires --sandbox")
    if args.compare_reader and not (args.sandbox or args.known_id == "live"):
        parser.error("--compare-reader requires --sandbox or --known-id live")
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]*", args.org):
        parser.error("Expected an organization login")
    report = {"revision": REVISION, "data_residency_host": args.host != "github.com",
              "credential_label": args.credential, "sandbox": args.sandbox, "observations": [],
              "acceptance": "requested" if args.enterprise else "not_requested"}
    if args.sandbox:
        print("Use only an approved disposable organization. Will create, modify and delete an INACTIVE entry.")
        if args.enterprise:
            print("Also running Terraform with ACTIVE entries using 192.0.2.0/24 and 198.51.100.0/24.")
        if input("Confirm the disposable organization by retyping " + args.org + " on " + args.host + " > ") != args.org:
            raise Stop("Cancelled.")
    path = Path("pr3443-" + secrets.token_hex(4) + ".json")
    with tempfile.TemporaryDirectory() as temp, path.open("x", encoding="utf-8") as out:
        report["completed"] = False
        try:
            if args.enterprise:
                binary, env = prepare(Path(temp), report)
            primary = secret("GitHub token (hidden) > ")
            reader = secret("Separate limited reader token (hidden) > ") if args.compare_reader else None
            if reader == primary:
                raise Stop("The reader should be a different credential.")
            probe = Probe(args, primary, report)
            ok = probe.preflight("preflight")
            if args.known_id:
                entry = secret("Known entry node ID (hidden) > ")
                _, row, found = probe.lookup("known_" + args.known_id, entry)
                if reader:
                    if not (found and row.get("same_id") and row.get("owner_matches")):
                        raise Stop("Could not verify the entry with the primary credential.")
                    probe.lookup("alternate_reader_live", entry, reader)
                    probe.lookup("owner_recheck", entry)
            elif args.sandbox:
                probe.sandbox(reader)
                if args.enterprise:
                    acceptance(probe, binary, env)
            elif not ok:
                raise Stop("Read-only preflight failed.")
            report["completed"] = True
        finally:
            json.dump(report, out, indent=2)
            print("Review the shareable report locally:", path)
            if args.sandbox:
                print("Verify in GitHub that the sandbox list is empty, even if the run failed.")
    print("Capture complete. Acceptance:", report["acceptance"])


if __name__ == "__main__":
    try:
        main()
    except Stop as e:
        sys.exit(str(e))
    except (OSError, EOFError, KeyboardInterrupt, subprocess.SubprocessError, getpass.GetPassWarning) as e:
        sys.exit("Stopped (" + type(e).__name__ + "). Check local setup and verify sandbox cleanup.")
