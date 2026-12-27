# BOINC pilot app

The node agent as a BOINC application. A volunteer attaches the AIs@home BOINC project in the
BOINC client they already run; the client then runs **pilots**: tasks that serve model calls for
the gateway for up to 4 hours and then end. Status: first version, not yet published on the
project. Linux (`x86_64-pc-linux-gnu`) and Windows (`windows_x86_64`, below) take the same pilot;
what differs on Windows is in [Windows](docs/windows.md).

The reference is in one page per part; new text goes in the page it belongs to.

- [How a pilot runs](docs/pilot.md)
- [Files](docs/files.md)
- [App versions](docs/app-versions.md)
  - [Two apps, one set of files](docs/app-versions.md#two-apps-one-set-of-files)
  - [Making an app version](docs/app-versions.md#making-an-app-version)
- [Windows](docs/windows.md)
- [AMD cards](docs/amd.md)
- [NVIDIA cards older than the RTX 30 series](docs/older-nvidia.md)
- [The wrapper (`wrapper/`)](docs/wrapper.md)
- [The bridge (`aisathome-bridge`)](docs/bridge.md)
- [Tiers and chat pilots (the bridge)](docs/bridge-tiers.md)
- [The validator (`validator/`)](docs/validator.md)
  - [Results never reported, or failed (`pilot_grant_unreported`)](docs/validator.md#results-never-reported-or-failed-pilot_grant_unreported)
- [The project's server files (`server/`)](server/README.md): pages, PHP hooks, plan classes, the
  scheduler patch
- [Open](docs/open.md)
