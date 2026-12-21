---
section: Fixed
---

- **A BOINC project folder that is a link no longer stops the pilot.** When the project folder, or
  a folder above it, was moved to another drive and left as a link or a Windows junction, every
  task ended within seconds with "project folder: The system cannot find the path specified." The
  pilot now opens the folder as BOINC names it, still reads nothing outside it, and when the folder
  cannot be opened says to move it back or reset the project. (node)
