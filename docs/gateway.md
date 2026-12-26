# Running a gateway

For operators of a gateway (the project server). Volunteers who want to run a node read
[the site's node docs](https://aisathome.org/node/) instead. The protocol between gateway and
nodes is in `protocol/PROTOCOL.md`.

The reference is in one page per part; new text goes in the page it belongs to.

- [Config, keys and requests](gateway/config.md)
  - [Which node served a request (operator keys only)](gateway/config.md#which-node-served-a-request-operator-keys-only)
  - [Unattended clients](gateway/config.md#unattended-clients)
  - [When a node fails in the middle of an answer](gateway/config.md#when-a-node-fails-in-the-middle-of-an-answer)
- [Accounts (sign-in, self-service keys)](gateway/accounts.md)
  - [Contact address and notice](gateway/accounts.md#contact-address-and-notice)
  - [Email sign-in (one-time code and link)](gateway/accounts.md#email-sign-in-one-time-code-and-link)
  - [A chat front end (Open WebUI)](gateway/accounts.md#a-chat-front-end-open-webui)
- [The account page](gateway/account-page.md)
- [Volunteer nodes (self-registered)](gateway/nodes.md)
- [Routing and protections](gateway/routing.md)
- [Answer checks and node signals](gateway/node-checks.md)
- [Host classes](gateway/host-classes.md)
- [Chat rules: operator terms](gateway/chat-rules.md)
- [Workload classes and science projects](gateway/tasks.md)
  - [The task queue when the disk fails](gateway/tasks.md#the-task-queue-when-the-disk-fails)
  - [Heartbeats](gateway/tasks.md#heartbeats)
- [Campaigns and external results](gateway/campaigns.md)
- [Public statistics](gateway/statistics.md)
  - [The latest node release](gateway/statistics.md#the-latest-node-release)
  - [Runner metrics](gateway/statistics.md#runner-metrics)
  - [Science reach](gateway/statistics.md#science-reach)
  - [Sessions per slot, measured](gateway/statistics.md#sessions-per-slot-measured)
  - [What limits science now](gateway/statistics.md#what-limits-science-now)
  - [Demand for autoscaling (design; not built yet)](gateway/statistics.md#demand-for-autoscaling-design-not-built-yet)
- [Connectors and pilots](gateway/connectors.md)
  - [Which account a pilot serves](gateway/connectors.md#which-account-a-pilot-serves)
  - [What a pilot may serve](gateway/connectors.md#what-a-pilot-may-serve)
  - [Held hosts](gateway/connectors.md#held-hosts)
  - [Ban emails](gateway/connectors.md#ban-emails)
- [The connector API](gateway/connector-api.md)
- [Linked accounts](gateway/linked-accounts.md)
- [Pilots wanted](gateway/pilots-wanted.md)
- [Endpoints](gateway/endpoints.md)
