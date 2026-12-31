package server

import "context"

// MonthNotSold lets an account without a plan connect after its free share of the month is used up. While nobody can buy
// a month (IOGRID_VPN_MONTH_SOLD, here and in billing-svc), the limit would be a closed door. What is used is
// counted and shown as ever.
type MonthNotSold struct{ Keys APIKeyValidator }

// Validate implements APIKeyValidator.
func (v MonthNotSold) Validate(ctx context.Context, apiKey string) (workspace, customer, tier string, err error) {
	workspace, customer, tier, err = v.Keys.Validate(ctx, apiKey)
	if err == nil && isFreeTier(tier) {
		tier = "SUBSCRIPTION_TIER_STARTER"
	}
	return workspace, customer, tier, err
}
