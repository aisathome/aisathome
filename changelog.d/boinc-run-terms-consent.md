---
section: Added
---

- **"Run on BOINC" asks you to accept the BOINC project's terms of use.** With the connector's
  new `terms_url` set, the form has an unticked box linking to the terms, and the BOINC bridge
  passes the consent to `create_account.php` (`consent_flag` and `source`), so BOINC records it
  and a project that requires consent for new accounts accepts them. (gateway)
