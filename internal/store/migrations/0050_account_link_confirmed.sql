-- A link is confirmed once its player redeems an in-game code; links made by lookup or by an admin start unconfirmed.
ALTER TABLE account_links ADD COLUMN confirmed boolean NOT NULL DEFAULT true;
ALTER TABLE account_links ALTER COLUMN confirmed SET DEFAULT false;
