# GitHub Enterprise Cloud check for PR #3443

The goal is to see what GitHub returns for the same allow-list entry before and after deletion, then verify Terraform's behavior on the proposed provider code. The report contains a summary of the responses. No report is uploaded.

## Before you start

- Use an approved **disposable GitHub Enterprise Cloud organization** where you are an organization owner. Only use write modes if the list is already empty, enforcement is already disabled and nobody else is changing settings. Keep production and enterprise policies intact. If a policy prevents testing, use the read-only options below.
- Use an authorized credential and network. The provider documentation suggests a classic PAT with `admin:org` if your workplace permits it. That scope is broad. Prefer a short-lived credential for a dedicated test identity. Follow [GitHub's SSO instructions](https://docs.github.com/en/enterprise-cloud@latest/authentication/authenticating-with-single-sign-on/authorizing-a-personal-access-token-for-use-with-single-sign-on) if applicable. Check [organization permissions and restrictions](https://docs.github.com/en/enterprise-cloud@latest/organizations/keeping-your-organization-secure/managing-security-settings-for-your-organization/managing-allowed-ip-addresses-for-your-organization).
- Extract the ZIP into a private folder on the test computer. Review `capture.py` before using it. Open a terminal there. Use Python 3.9+ with the standard library. On Windows substitute `py -3` for `python3`. Use an interactive terminal, without transcript logging. Credentials are prompted with echo off. Never put them on the command line.
- Replace `ORG` with the organization login and `SLUG` with the enterprise slug. For GitHub Enterprise Cloud with data residency, append `--host YOURSUBDOMAIN.ghe.com` to the command. The default is github.com. Python needs direct HTTPS connectivity to the [GraphQL endpoint](https://docs.github.com/en/enterprise-cloud@latest/graphql/guides/forming-calls-with-graphql).
- Optional metadata flag `--credential classic`, `--credential fine-grained` or `--credential app` labels the primary token type. It grants no permissions. Only use an already approved access token, never an app key.

## Pick one run

**Most evidence in one session** requires Go 1.27+ and Terraform CLI on PATH. Go needs access to dependencies through your normal module cache or authorized proxy. It compiles the bundled source before asking for a token.

```sh
python3 capture.py --org ORG --sandbox --enterprise SLUG
```

1. The script asks you to confirm the organization. It requires admin access, disabled enforcement and an empty list before writing. It never changes enforcement.
2. It creates one inactive entry, changes its IP in place, renames it while disabled and clears its name. It attempts cleanup using only the ID returned by create. It issues the provider's exact lookup immediately after deletion and again at roughly 2 and 10 seconds. An independent list query checks that the sandbox is empty.
3. **Adding `--enterprise SLUG` runs a separate test that temporarily creates an active entry.** It runs only `TestAccGithubOrganizationIpAllowListEntry` from the bundled provider, using the primary token in the child process environment. It checks three imports, the update plan, stable ID across edits, disabled rename, name removal, default activation and destroy. It rechecks the empty list independently. No provider installation or checkout is required.

**Python only** runs steps 1 and 2. Use this if active entries are undesirable or if the build cannot run.

```sh
python3 capture.py --org ORG --sandbox
```

**Optional high-value comparison**. Append `--compare-reader` to either command if you already have a second authorized test credential that can resolve the organization but is expected to lack allow-list access. The script queries the same live ID with that credential, bracketed by owner reads. It uses the second credential for one read only. Do not revoke access or change policy to arrange this. If both credentials see the entry, the comparison cannot tell us how denied reads behave.

## Read-only alternatives

```sh
python3 capture.py --org ORG
python3 capture.py --org ORG --known-id deleted
python3 capture.py --org ORG --known-id live --compare-reader
```

The first command checks availability and permissions only. The second needs a real GraphQL ID from a previously deleted entry in that organization. The last needs an existing organization-owned entry ID and two approved credentials. Omit `--compare-reader` for a single live read. The node ID is prompted locally. Do not guess IDs or send state files. A fabricated ID can exercise a different error path.

## Check cleanup and return the evidence

After **any** write attempt, including a timeout or interruption, verify the sandbox list in the GitHub UI before leaving. If cleanup failed, identify only this run's disposable entries using the local reference and the following values. Names can be empty after the last edit. Do not delete an entry of uncertain origin.

| Phase | Initial range | Updated range | Possible names |
| --- | --- | --- | --- |
| Python, inactive | `192.0.2.64/28` | `198.51.100.64/28` | Printed `pr3443-…` name, same with `-new`, empty |
| Terraform, initially active | `192.0.2.0/24` | `198.51.100.0/24` | Test entry, Updated entry, Renamed while disabled, empty |

Revoke temporary test credentials per workplace policy. Review the new `pr3443-*.json` and share **only that report** if allowed. It includes booleans about settings and ownership, response shapes, error categories, timing, and test results. No tokens, logins, node IDs, hostnames, IP values or raw messages are copied to the report. Keep terminal output, logs, authorization headers and Terraform state private. A failure report is useful too. If a message is classified as `other` or Terraform fails, a manually sanitized description of the failure can help. Omit identifying details.

- `completed` means the capture finished. Check `acceptance` separately. Only `passed` counts as a passing acceptance run.
- For each lookup, inspect `http`, `data`, `org_resolved`, `node`, `errors_field` and `errors` together. An absent data object is a different case from a missing key inside an otherwise successful data object.
- The precise case of interest is HTTP 200 with object data, resolved organization, `node` marked `omitted` and no errors. Explicit `null` is distinct. Missing-node errors classified as `exact` or `exact_with_period` match the provider's expected message **including the queried ID**. The report retains error order.
- If the limited reader gets the same apparent absence as a deleted entry while both owner reads succeed, the provider may clear state on lost permissions. A successful run only describes the tested credential and environment.

The source snapshot includes the Go package, internal helpers, module files and license from revision `868467ead10a9a3d45a71d808ebb899db8326863` of the continuation of [integrations/terraform-provider-github#3443](https://github.com/integrations/terraform-provider-github/pull/3443). The probe is separate from the proposed provider code.
