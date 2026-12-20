---
section: Added
---

- **The science database's schema version as data: `gateway/science_schema.json`.** The file holds
  the version a commit's gateway writes into `science.db`, so a deployment can check before a
  deploy or a rollback whether an existing database fits the build, without reading the Go
  source. A test keeps it equal to the number of migrations. (gateway)
