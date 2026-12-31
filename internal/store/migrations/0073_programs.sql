-- A program shares the table with the servers but has no players, so nobody claims it and it is never idle.
ALTER TABLE servers ADD COLUMN program boolean NOT NULL DEFAULT false;
