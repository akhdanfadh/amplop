// contract is the API contract, api/generated/openapi.json, for a test
// that reads it, e.g. which writes it marks x-idempotent.
// oxlint-disable-next-line eslint/no-restricted-imports -- the contract sits outside src/, so no @/ path reaches it.
export { default as contract } from "../../../api/generated/openapi.json";
