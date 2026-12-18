-- Multi-account routing: account tier, routability and Allot identity;
-- canonical model and Allot quota group of discovered models; the routing
-- policy of agent and team profiles (JSON of the domain RoutingPolicy).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE provider_accounts ADD COLUMN tier TEXT NOT NULL DEFAULT 'subscription';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE provider_accounts ADD COLUMN routable BOOLEAN NOT NULL DEFAULT TRUE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE provider_accounts ADD COLUMN allot_provider TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE provider_accounts ADD COLUMN allot_account TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE discovered_models ADD COLUMN canonical_model TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE discovered_models ADD COLUMN allot_group TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profiles ADD COLUMN routing TEXT NOT NULL DEFAULT '{}';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE team_profiles ADD COLUMN routing TEXT NOT NULL DEFAULT '{}';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE team_profiles DROP COLUMN routing;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profiles DROP COLUMN routing;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE discovered_models DROP COLUMN allot_group;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE discovered_models DROP COLUMN canonical_model;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE provider_accounts DROP COLUMN allot_account;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE provider_accounts DROP COLUMN allot_provider;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE provider_accounts DROP COLUMN routable;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE provider_accounts DROP COLUMN tier;
-- +goose StatementEnd
