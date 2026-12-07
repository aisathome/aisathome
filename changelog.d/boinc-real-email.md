---
section: Changed
---

- **"Run on BOINC" makes the account with your real email address, so your credit adds up across
  BOINC projects.** BOINC's cross-project id comes from the address, so statistics sites and
  Gridcoin join our credit to your other projects only when the address is the same. The form asks
  for the address, starting with your verified contact address. An address the gateway already
  knows is yours (that one, or the address an email account signs in with) is used at once; any
  other gets a six-digit code by email first, so nobody can put someone else's address on our
  project. Without email sign-in configured, only a known address is taken. If our BOINC project
  already has an account with that address, the card offers to link it with its BOINC password,
  which goes to BOINC as its hash only. "Claim" takes the email and password as well as the account
  key. Without a chosen password the bridge still makes one, "Show my BOINC password" still shows
  it (type the account's address), and BOINC's own password reset works too. New links never get a
  made-up address; old ones keep it, and their card says their credit stays apart from your other
  BOINC projects, with the steps to change the address. The bridge answers `"reason":
  "email_taken"` for an address that has a user already (science database migration 8). (gateway)
