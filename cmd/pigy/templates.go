package main

// The templates of the generated files.
// The _migrations table is the contract with the migsql package.

const initSQL = `CREATE TABLE _migrations (
   id      INTEGER NOT NULL,
   applied TIMESTAMPTZ,
   title   VARCHAR(255),
   PRIMARY KEY (id)
);

INSERT INTO _migrations (id, applied, title) VALUES (0, now(), 'init');
`

const upTemplate = `INSERT INTO _migrations (id, title, applied) VALUES ({{.Number}}, '{{.Title}}', now());
-- Write your forward migration SQL statements below.
`

// The division by zero fails the migration if the record does not exist.
const downTemplate = `WITH deleted AS (DELETE FROM _migrations WHERE id = {{.Number}} RETURNING id) SELECT 1/count(*) FROM deleted;
-- Write your rollback SQL statements below.
`
