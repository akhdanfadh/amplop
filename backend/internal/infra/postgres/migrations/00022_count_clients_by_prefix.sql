-- +goose Up
-- Registration attempts count a client as clientprefix.Parse does:
-- an IPv4 address alone, or an IPv6 /64. Each saved address becomes that
-- prefix, written as Go writes it, so attempts made before still count.
ALTER TABLE registration_attempts RENAME COLUMN client_addr TO client_prefix;

UPDATE registration_attempts SET client_prefix = network(set_masklen(
    client_prefix::inet, CASE family(client_prefix::inet) WHEN 4 THEN 32 ELSE 64 END
))::text;

-- +goose Down
-- A prefix keeps only its first address: the saved one for IPv4, the start
-- of the /64 for IPv6.
UPDATE registration_attempts SET client_prefix = host(client_prefix::cidr);

ALTER TABLE registration_attempts RENAME COLUMN client_prefix TO client_addr;
