---
section: Fixed
---

- **A guard gives the same tool call the same verdict every time.** The strings in a call's arguments
  were collected in Go's map order, which differs from run to run, and joined into one command text,
  where a line continuation joins a string to the next: a call with nested objects could be stopped
  on one run and pass on another. An object's strings are now taken by key. (gateway)
