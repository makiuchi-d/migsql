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

const upTemplate = `INSERT INTO _migrations (id, title, applied) VALUES ({{.Version}}, '{{.Title}}', now());
-- Write your forward migration SQL statements below.
`

const downTemplate = `CALL _migration_exists({{.Version}});
DELETE FROM _migrations WHERE id = {{.Version}};
-- Write your rollback SQL statements below.
`
