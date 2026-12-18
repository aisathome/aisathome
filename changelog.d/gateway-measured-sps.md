---
section: Added
---

- **Sessions per slot, measured.** The gateway measures how many science sessions one GPU slot
  serves (leased tasks over busy slots, 30-minute average, at most `sessions_per_slot`, and no
  more than now while workers wait at their slot gate). A connector with `sessions_per_slot_mode`
  `measured` sizes its pilots by it, times `target_utilisation` (0.85), and `reach` counts the same
  number. The default, `configured`, is unchanged; the demand answer, `now.pilots` and the log
  carry both modes' numbers so they can be compared first. (gateway)
- **The BOINC bridge reports its hosts.** With `host_report` on, the bridge counts the hosts that
  contacted the scheduler lately: running a pilot, idle and able to run one, or not by reason (GPU
  memory, compute capability, driver, platform, beta only, no NVIDIA card). Counts only. The
  gateway shows them in `now.pilots.hosts` and names `no_eligible_hosts` when pilots wait unsent
  and no idle host fits. (bridge) (gateway)
