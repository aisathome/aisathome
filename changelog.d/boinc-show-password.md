---
section: Added
---

- **"Show my BOINC password".** A BOINC account made with "Run on BOINC" without a chosen password
  now has one you can see: the button on the BOINC card asks the bridge, which derives the password
  it chose, checks it with BOINC and answers it. The page shows it once, with your login and where to
  sign in to change the password or the address; it is never stored or logged. At most 3 a day; once
  the password was changed on the BOINC site it is "not available". The bridge's new `password_secret_file` keeps those passwords
  through a new connector key. (gateway, bridge)
