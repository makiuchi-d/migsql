package main

// The templates of the generated files.
// The _migrations table is the contract with the migsql package.

const initSQL = `CREATE TABLE _migrations (
   id      INTEGER NOT NULL,
   applied DATETIME,
   title   VARCHAR(255),
   PRIMARY KEY (id)
);

INSERT INTO _migrations (id, applied, title) VALUES (0, now(), 'init');

DELIMITER //

CREATE PROCEDURE _migration_exists(IN input_id INTEGER)
BEGIN
  IF NOT EXISTS (SELECT 1 FROM _migrations WHERE id = input_id) THEN
    SIGNAL SQLSTATE '45000'
      SET MESSAGE_TEXT = 'migration not found';
  END IF;
END//

DELIMITER ;
`

// The record of _migrations is changed last, so that a failure in the
// middle leaves the record as before and running again stops at the error.
const upTemplate = `-- ---- Write your forward migration SQL statements below. ----


-- ---- Write your forward migration SQL statements above. ----
INSERT INTO _migrations (id, title, applied) VALUES ({{.Version}}, '{{.Title}}', now());
`

const downTemplate = `CALL _migration_exists({{.Version}});
-- ---- Write your rollback SQL statements below. ----


-- ---- Write your rollback SQL statements above. ----
DELETE FROM _migrations WHERE id = {{.Version}};
`
