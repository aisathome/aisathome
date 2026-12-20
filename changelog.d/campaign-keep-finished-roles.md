---
section: Changed
---

- **A late resubmission no longer reopens a finished campaign.** A project's `campaign_auto_finish`
  takes `keep_finished_roles`, task roles whose new tasks never reopen a finished campaign
  (prove2me: `["submit"]`). The campaign keeps its status and end date; when the project posts the
  submission's verdict as an external result, the campaign's result counts still go up. A late
  proof task still reopens its campaign. Without the setting nothing changes. (gateway)
