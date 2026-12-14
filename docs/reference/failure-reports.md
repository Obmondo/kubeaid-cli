# Failure reports

When a clusteraid run fails, it saves a failure report next to the log file and asks whether to
send it to the KubeAid project. Nothing is sent unless you pick "Send it".

## How it works

```mermaid
%%{init: {"theme": "base", "themeVariables": {"fontFamily": "-apple-system, BlinkMacSystemFont, Segoe UI, Helvetica, Arial, sans-serif", "fontSize": "15px", "primaryColor": "#ffffff", "primaryBorderColor": "#94a3b8", "primaryTextColor": "#0f172a", "lineColor": "#64748b", "edgeLabelBackground": "#ffffff"}}}%%
flowchart TD
  fail(["The run fails"]) --> save["Build the report without secrets<br/>and save it next to the log file"]
  save --> skip{"Config mistake, CI,<br/>or no terminal?"}
  skip -->|yes| path["Print where the report is"]
  skip -->|no| ask{"Send this report?"}
  ask -->|"Show me the full report first"| full["Print the full report"]
  full --> ask
  ask -->|"Don't send (default),<br/>Ctrl+C, or 5 minutes"| link["Print the issues link"]
  ask -->|"Send it"| email["Ask for an email, optional"]
  email --> send["Send to api.obmondo.com"]
  send -->|sent| id["Print the report ID"]
  send -->|failed| why["Say why and print<br/>the issues link"]
  path --> exit(["Exit with code 1"])
  link --> exit
  id --> exit
  why --> exit

  classDef muted fill:#f8fafc,stroke:#cbd5e1,color:#64748b
  classDef cli fill:#eef2ff,stroke:#6366f1,stroke-width:2px,color:#1e1b4b
  classDef good fill:#f0fdf4,stroke:#16a34a,stroke-width:2px,color:#052e16
  class fail,exit muted
  class send cli
  class id good
```

Sending or not, the run exits with code 1 and its original error. A failure that logged no error,
like a mistyped flag, has no report.

## What a report contains

| Field | Example |
|---|---|
| Version and platform | `v0.33.1`, `linux/arm64` |
| Command | `clusteraid cluster bootstrap` |
| Provider | `hetzner`. Empty if the run failed before reading `general.yaml` |
| Step | `Setting up the management cluster: Installing ArgoCD` |
| Error | The error the run stopped on |
| Earlier errors | Up to 10 errors logged before it, like the status and events of a Helm install, Argo CD sync or Cluster API wait that failed |
| Email | Only if you give one. It isn't in the saved file |

The saved file is exactly what would be sent, apart from the email. It never contains the log
file, `general.yaml` or `secrets.yaml`, and the errors in it are at most 64 KiB together.

## What is left out

Before a report is saved, clusteraid removes:

- every value in `secrets.yaml` except the AWS profile name, whatever its length, also base64
  encoded or JSON escaped;
- any base64 value that decodes to text holding a secret, like a values file in a Kubernetes
  Secret or a Docker config's `auth`;
- SSH and other private keys, the bootstrap `--token`, and the values of environment variables
  named like a password, secret, token, key or credential;
- tokens and passwords it recognises in text: AWS access key IDs, GitHub and GitLab tokens, JSON
  Web Tokens, `Authorization` headers, `password=...` style values and credentials in URLs;
- your home directory, which becomes `~`.

It only removes what it recognises, and keeps environment values shorter than 6 characters. Host
names, IP addresses, cluster names and repository URLs stay in, because they often explain the
failure. If you're unsure, look at the full report before you send it.

## Where a report goes

To the webtee service in Obmondo's API at `api.obmondo.com`, over TLS. You don't need an Obmondo
account. Reports are kept for 90 days. The KubeAid developers may quote one in a public GitHub
issue, never with your email. An email is only used to ask you about the failure and to tell you
when it's fixed.

If sending fails, clusteraid says why: no network, the server is busy, or the server isn't
taking reports.

## When clusteraid doesn't ask

It saves the report and prints where it is, without asking, when:

- the config files caused the failure, like a YAML error or a value that fails validation. The
  error already says what to fix;
- `CI` or `KUBEAID_CLI_NO_FAILURE_REPORT` is set to a non-empty value;
- input or error output isn't a terminal.

Apart from a config mistake, it also prints the link to open an issue.

## Reporting a failure yourself

Open an issue at <https://github.com/Obmondo/clusteraid/issues/new> and attach the saved report,
named like `<log name>-failure-report.txt`.

## For contributors

- The flow is in [`pkg/utils/failure`](../../pkg/utils/failure). `failure.Exit()` runs it, so
  every fatal error that goes through `assert` or `main` gets a report. A panic in the main
  goroutine is recovered by `failure.ReportCrash()`, deferred in both binaries' `main`, and
  reported with its stack. A panic in another goroutine still ends the run without a report.
- The report is built from the errors logged during the run. To get more detail into reports, log
  it as an error, the way `pkg/utils/kubernetes/failure_details.go` does. Use
  `logger.LogFailureDetail` for detail the terminal already showed.
- For a mistake in the user's config files, use `assert.AssertConfigErrNil`, `assert.AssertConfig`
  or `failure.MarkConfigMistake()`, so the report isn't offered.
- To keep another secret out of reports, call `failure.AddSecret(value)`.
- The message is defined in [`webtee.proto`](../../pkg/utils/failure/webtee/webtee.proto). After
  changing it, run `make generate-proto` and make the same change in obmondo-api-go's
  `pkg/webtee/logs.proto`.
