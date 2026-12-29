-- Which account an invitation registered, the address it registered from and
-- the approximate place that address was in at the time.
ALTER TABLE account_invitations ADD COLUMN redeemed_by TEXT REFERENCES accounts(identity_id);
ALTER TABLE account_invitations ADD COLUMN redeemer_ip TEXT NOT NULL DEFAULT '';
ALTER TABLE account_invitations ADD COLUMN redeemer_country TEXT NOT NULL DEFAULT '';
ALTER TABLE account_invitations ADD COLUMN redeemer_city TEXT NOT NULL DEFAULT '';

-- Registration stamps the account and then its invitation in one transaction,
-- so an earlier redemption's account was created in that second or the one
-- before. It is matched only when that pairs one account with one redemption;
-- the rest stay unknown rather than name the wrong account.
UPDATE account_invitations SET redeemed_by=(
    SELECT a.identity_id FROM accounts a
    WHERE a.created_at BETWEEN account_invitations.redeemed_at-1 AND account_invitations.redeemed_at)
WHERE redeemed_at IS NOT NULL
    AND (SELECT count(*) FROM accounts a JOIN account_invitations o ON o.redeemed_at BETWEEN a.created_at AND a.created_at+1
        WHERE a.created_at BETWEEN account_invitations.redeemed_at-1 AND account_invitations.redeemed_at)=1;
