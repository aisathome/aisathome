# Files

Part of [BOINC pilot app](../README.md).

| File | What |
|---|---|
| `job.xml` | the wrapper's job file (part of the app version; the same for both production apps): the production gateway |
| `job-staging.xml` | the same job file with the staging gateway, for the staging apps' app versions (`app-version.sh --staging`) |
| `job-windows.xml`, `job-windows-staging.xml` | the same two job files for the Windows app versions (`app-version.sh --platform windows_x86_64`): the project folder taken from the model's (`--project-dir-of-model`: no absolute path on the command line, which BOINC shows publicly), and no `PATH` |
| `templates/pilot_in.xml` | input template: file 0 the model, a remote sticky file from its pinned Hugging Face URL (`create_work --remote_file URL NBYTES MD5`, open name `model.gguf`); file 1 the credential (open name `credential`); one result, no quorum, 2-day deadline, 6 GiB memory bound, a runtime estimate of at most 4 hours (above) |
| `templates/pilot_draft_in.xml` | input template of a tier with its own drafter (`muse-big`): `pilot_in.xml` with the drafter as file 1, a second remote sticky file (open name `drafter.gguf`, which `job.xml` hands the pilot as `--drafter`), the credential as file 2, and a disk bound of 21 GB (the model, the drafter and `pilot_in.xml`'s headroom) |
| `templates/pilot_out.xml` | output template: the summary (`summary.json`, at most 64 KB) |
| `app-version.sh` | lays out one app version for a project's `apps/` folder, unsigned |
| `wrapper/` | builds the app's main program, BOINC's stock wrapper, reproducibly with libzip linked in, and tests it in clean distro images (below); `fetch-windows.sh` fetches BOINC's own Windows wrapper, pinned |
| `bridge/` | the bridge between the project and a gateway (below) |
| `validator/` | the pilot app's validator, which grants the bridge's credit, and its grant program for results never reported or failed (below) |

A work unit's command line is `--passthrough_child`, and from a bridge with tiers `--passthrough_child --tier <tier>`.
The command line goes to the wrapper, which refuses options it does not know; it hands what
follows `--passthrough_child` to the task (`<append_cmdline_args/>` in `job.xml`), followed by the
volunteer's `app_config.xml` `<cmdline>` (which is how a volunteer sets `--cache-ram`; that is why
`<append_cmdline_args/>` stays, and why every work unit carries `--passthrough_child`).

**The gateway is the app version's.** `job.xml` names the production gateway
(`wss://api.aisathome.org/v1/node/connect`), and `job-staging.xml` the staging one; each is part of
a signed app version, so whoever controls the project's server, its database or the bridge's host
cannot point pilots at a gateway of their own (which would receive the credential, the people's
requests and the pilot's answers). Staging therefore has its own apps (for example `pilot_staging`
and `pilot_std_staging`, with the same plan classes) whose app versions take `job-staging.xml`, and
the staging bridge's `tiers` name those apps: a work unit picks its app, never its app version, so
staging and production must never share an app.

**A work unit may set only `--tier` and `--cache-ram`.** `job.xml`'s command line
ends with `--work-unit`, and the wrapper appends the work unit's arguments (and the volunteer's
`app_config.xml` `<cmdline>`) after it. `job.xml` is part of the signed app version; the work unit
comes from the project's server, which signs nothing. So the pilot takes after `--work-unit` only
the tier (one of the signed tier table's, whose pinned SHA-256 the model file must then have) and
the prompt cache's size (capped, below). Any other argument there, such as `--gateway` with another
URL, `--llama-server`, `--engine-archive`, `--engine-dir`, `--model`, `--project-dir`,
`--engine-log` or `--boinc-dir`, makes the pilot exit 2 before it starts anything: the gateway, the
engine, the model and the bundle are always the app version's own and the task's pinned model. A
`--gateway` that repeats the job file's own URL exactly is let through, because work units made
before the bridge stopped sending it carry it; it changes nothing.

**Changing over.** App versions before 1.04 have no gateway in `job.xml` and need it from the
work unit. The bridge's `pilot_gateway` (legacy) keeps putting it there: set it while such app
versions can still be sent, and remove it once they are deprecated. A 1.04 pilot accepts it,
because it is the same URL.
