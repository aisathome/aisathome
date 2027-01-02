# Open

Part of [BOINC pilot app](../README.md).

- **Held hosts.** A held host (`docs/gateway/connectors.md`, "Held hosts") still gets work units from BOINC:
  the gateway ends each at its bind, so it never serves, and its result is invalid. Blocking a host in
  BOINC itself needs a write to the project's database, and the bridge stays read-only on it by
  design. For a host that keeps coming back, the project's administrator blocks it by hand, with the
  host id from `accounts nodes` or the ops page:

  ```sql
  UPDATE host SET max_results_day = -1 WHERE id = <host id>;  -- block
  UPDATE host SET max_results_day = 0 WHERE id = <host id>;   -- undo (0: the project's default)
  ```

  BOINC's scheduler then refuses every request from that host for the whole project ("Not accepting
  requests from this host", and the client waits a day before asking again; `handle_request.cpp`). A
  volunteer who detaches and attaches again gets a new host id, which a gateway hold does not cover
  either; holding the BOINC user (`hold_users`) or banning the user in BOINC covers that.

- The pilot starts a fresh 4-hour budget when the client restarts a task it quit.
- The client counts the pilot's whole working set, prompt cache included, against its limit; the
  cache rule above keeps the pilot to half of it and to the declared 6 GiB, measured only on one
  32 GB machine (3.0 GB before the cache filled).
- **A card below the speed floor** still gets tasks and downloads the model once: plan classes cannot
  tell its speed. Its first task ends with `slow` after the test, the next ones at once (the refusal is
  remembered for 6 hours).
  - **On Linux** the pilot asks the client to postpone the task until the next test, as BOINC's
    `boinc_temporary_exit` does (`node/pilot/postpone.go`). The client shows "Postponed: this GPU writes
    11.8 tokens/s after a long prompt, AIs@home needs 12; ...", records no error, gives the GPU to other
    projects, and fetches no GPU work from this project meanwhile (also after the client restarts; seen with
    client 7.24.1 and the stock wrapper). The bridge cancels the work unit
    after `unconnected_minutes`, as for any pilot that never connects; the client then drops the task
    ("Cancelled by server", which does not lower the quota) and may take another, which is postponed at
    once for the time that is left. A task that is not cancelled completes without an error or credit when
    the delay is over, and the next one tests the card. The client also ends the delay when any other GPU
    task on the machine ends, so there it completes sooner; BOINC counts it as a success, which raises the
    host's quota, up to `daily_result_quota`. And a postponed task holds back new work for the machine's
    other cards of the same maker, also for one that is fast enough. So such a card holds one pilot at a
    time, about one every 2 hours, and the gateway counts each as supply for its first 30 minutes.
  - **On Windows** the client looks at the stock wrapper's finish file before the postponement, and the
    wrapper writes it once the pilot has exited. So the pilot ends the wrapper itself with exit code 0
    (TerminateProcess) after it has written the postponement and before it exits: no finish file, and the
    client postpones the task as on Linux. The wrapper's checkpoint then says its task is not done, so when
    the delay is over (or another GPU task on the machine ends it) the client starts the wrapper again,
    which runs the pilot again: it refuses at once for the time that is left, or tests the card once the
    refusal is forgotten. The pilot ends the wrapper only while it is still its parent and its program is a
    BOINC wrapper (`wrapper*.exe`) in the pilot's own folder, the project folder; otherwise, or when ending it fails, the task ends as an error as before,
    and BOINC's quota for failing hosts cuts the tasks the host gets: each error lowers its jobs a day for
    that app version by one, down to one, and each success doubles them again, up to the project's
    `daily_result_quota` (`config.xml`); that only bites with a small quota (`make_project`'s default,
    500, lets a failing host take hundreds of tasks a day), so the project sets a small one. The client gives up on a task after 100 postponements ("too many
    boinc_temporary_exit()s"), which before the bridge's cancel only a machine whose other GPU tasks end
    every minute or so reaches. Checked against the client's source and under the real wrapper in CI
    (`wrapper_windows_test.go`), not yet on a volunteer's machine.
  - When the speed test could count the memory other programs held on the card (an AMD card on Windows:
    during the test; otherwise what the card did not offer before the engine loaded), the refusal says how much, from 1 GiB.
- **A card whose memory other programs hold** can pass the free-memory check and still fail when the engine
  allocates the model or its context (`cudaMalloc failed: out of memory`, `ErrorOutOfDeviceMemory`, "unable to
  allocate CUDA0 buffer"). The pilot does not start the engine again after such a failure before it served: it
  ends with `gpu_memory`, says how much memory other programs hold on the card once the engine stopped (or, when
  the card cannot be listed then, what it did not offer before the engine started; with CUDA only: Vulkan's
  listing gives a budget for one process, not other programs' use), stops the engine before its supervisor
  starts it again, and postpones the task for
  an hour as above ("Postponed: this GPU ran out of memory loading the model; ..."; `node/pilot/gpumem.go`).
  Both refusals tell the volunteer in one frame (`node/pilot/refusal.go`): what happened, the memory other
  programs hold when it was measured, and whether the task was postponed or ended.
  The next start tries the load again; nothing is remembered between tasks. After the pilot served, such a
  failure counts as any other engine failure.
- **An engine on the CPU.** llama.cpp does not fail when CUDA does not start in it or when it puts fewer
  layers on the card than asked: it runs on the processor. At every start of the engine the pilot reads where
  it put the model (`load_tensors: offloaded N/M layers to GPU`, the model's buffers, `ggml_cuda_init: failed`);
  on the CPU it serves nothing from it, with the reason `cpu`. Before it served, the task is postponed for an
  hour as above ("Postponed: the engine ran on the processor, not on this GPU; ..."). A restart while it serves
  that lands on the CPU pauses the pilot at once, and it leaves with `pilot: engine` and ends the task, for the
  credit of what it served; it is never postponed then, as that close reason ends its credential
  (`node/pilot/cpufallback.go`). The installed node does not read this yet.
- **A card that reads slowly** passes the floor, which measures writing. The node agent gives up on a request
  whose first token takes over 300 seconds (the gateway after 330) and the gateway redoes it on another node.
  A Radeon Pro VII with Vulkan reads about 150 tokens/s, so there a new prompt of more than about 45,000
  tokens fails after 5 minutes, though its context is 81,920.
- The gateway mints per-pilot credentials (`pc-<hex>.<secret>`, "Connectors and pilots" in
  `docs/gateway/connectors.md`): one pilot, one connection at a time, until the pilot ends or its deadline
  passes; the node agent takes its node id from it. The bridge (below) requests them; a test work
  unit made by hand needs one too (the pilot refuses any other form). The project keeps the credential file in
  its download folder until the work unit is done and the file deleter removes it; the credential
  dies with the pilot, which makes that copy worthless.
