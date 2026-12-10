---
section: Changed
---

- **Chat headroom pilots go only to volunteers who opted in to chat.** The pilots a connector keeps
  for people's chats and API calls (`chat_headroom`) are now chat pilots, each made for one
  connector user whose account chose science, chat and API, and the BOINC bridge assigns each one's
  work unit to that BOINC user (`create_work --target_user`). A volunteer who signed up for science
  only no longer gets them; ordinary science pilots still go to any host. The demand counts chat
  pilots apart, in `chat`. (gateway, bridge)
