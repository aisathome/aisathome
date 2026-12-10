---
section: Changed
---

- **Chat headroom pilots go only to volunteers who opted in to chat.** The pilots a connector keeps
  for people's chats and API calls (`chat_headroom`) are now chat pilots, each made for one host
  that ran a pilot and whose user's account chose science, chat and API, and the BOINC bridge
  assigns each one's work unit to that host (`create_work --target_host`). A volunteer who signed up
  for science only no longer gets them; ordinary science pilots still go to any host. The demand
  counts chat pilots apart, in `chat`. The pilot validator now finds the pilot of a result BOINC
  made for assigned work. (gateway, bridge)
