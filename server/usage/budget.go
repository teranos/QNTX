package usage

import (
	"context"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
)

// "The $20.00 is shown, but you can't change it there. lame"

// 「[Opus 5.5] isActionsBudget is whether a budget is the one GitHub stops an organization's Actions at.」
func isActionsBudget(budget *protocol.GitHubBillingBudgetsBudget) bool {
	return budget.GetBudgetProductSku() == "actions" && budget.GetBudgetScope() == "organization"
}

// 「[Opus 5.5] actionsBudget is the organization's Actions budget as GitHub has it, or nil where it has none.」
func actionsBudget(as context.Context, gh Asker, org string) (*protocol.GitHubBillingBudgetsBudget, error) {
	for page := int64(1); ; page++ {
		budgets, err := gh.GetAllBudgetsForAnOrganization(as, &protocol.GitHubGetAllBudgetsForAnOrganizationRequest{Org: org, PerPage: usagePage, Page: page})
		if err := saidNo(err, budgets); err != nil {
			return nil, errors.Wrapf(err, "the budgets of %s were not read", org)
		}
		for _, budget := range budgets.GetBudgets() {
			if isActionsBudget(budget) {
				return budget, nil
			}
		}
		if !budgets.GetHasNextPage() {
			return nil, nil
		}
	}
}

// 「[Opus 5.6] setMonthMax is GitHub stopping an organization's Actions at what to makes of the dollars a month that stand: the budget is」
// 「[Opus 5.5] changed where it stands, or not at all. As the App's installation, GitHub answered sbvh-nl's (2026-12-17)」
// 「[Opus 5.5] PATCH and POST of a budget with 404 Not found, and its DELETE with 200, so it is never taken away; the」
// 「[Opus 5.5] owner's own login changed it where it stands. It is changed with the GitHub login of the system namespace.」
// "Should Usage change the $20 with your GitHub login instead of the App?" "go ahead"
func setMonthMax(ctx context.Context, gh Asker, installation int64, org string, to func(stands int64) int64) (dollars int64, how string, err error) {
	as := services.AsInstallationOf(ctx, installation)
	old, err := actionsBudget(as, gh, org)
	if err != nil {
		return 0, "", err
	}
	if old == nil {
		return 0, "", errors.Newf("%s has no Actions budget on GitHub to change", org)
	}
	dollars = to(old.GetBudgetAmount())
	if old.GetBudgetAmount() == dollars {
		return dollars, "it stood at that", nil
	}
	changed, err := gh.UpdateABudgetForAnOrganization(ctx, &protocol.GitHubUpdateABudgetForAnOrganizationRequest{Namespace: auth.NamespaceSystem, Org: org, BudgetId: old.GetId(), BudgetAmount: dollars})
	if err := saidNo(err, changed); err != nil {
		return 0, "", errors.Wrapf(err, "GitHub did not change the Actions budget of %s; the one of $%d stands", org, old.GetBudgetAmount())
	}
	return dollars, "changed where it stands", nil
}

// 「[Opus 5.5] sayMonthMax is ROOT saying what an organization's Actions may be billed a month: GitHub's own budget.」
// 「[Opus 5.6] to is given what stands at GitHub now, which this node may have read before it was changed.」
func (s *Usage) sayMonthMax(ctx context.Context, gh Asker, org string, to func(stands int64) int64) error {
	s.bills.mu.Lock()
	var installation int64
	for _, owner := range s.bills.owners {
		if owner.name == org && !owner.person {
			installation = owner.installation
		}
	}
	s.bills.mu.Unlock()
	if installation == 0 {
		return errors.Newf("%s is no organization whose bill this node reads", org)
	}
	s.bills.budgeting.Lock()
	defer s.bills.budgeting.Unlock()
	dollars, how, err := setMonthMax(ctx, gh, installation, org, to)
	if err != nil {
		return err
	}
	s.bills.mu.Lock()
	for i := range s.bills.owners {
		if s.bills.owners[i].name == org {
			s.bills.owners[i].max, s.bills.owners[i].hasMax = float64(dollars), true
		}
	}
	s.bills.mu.Unlock()
	s.logger.Named("usage").Infow("The Actions budget of an organization was said", "org", org, "dollars", dollars, "how", how)
	return nil
}
