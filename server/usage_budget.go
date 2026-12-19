package server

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
func actionsBudget(as context.Context, gh usageAsker, org string) (*protocol.GitHubBillingBudgetsBudget, error) {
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

// 「[Opus 5.5] setMonthMax is GitHub stopping an organization's Actions at dollars a month from now on: the budget is」
// 「[Opus 5.5] changed where it stands, or not at all. As the App's installation, GitHub answered sbvh-nl's (2026-12-17)」
// 「[Opus 5.5] PATCH and POST of a budget with 404 Not found, and its DELETE with 200, so it is never taken away; the」
// 「[Opus 5.5] owner's own login changed it where it stands. It is changed with the GitHub login of the system namespace.」
// "Should Usage change the $20 with your GitHub login instead of the App?" "go ahead"
func setMonthMax(ctx context.Context, gh usageAsker, installation int64, org string, dollars int64) (string, error) {
	as := services.AsInstallationOf(ctx, installation)
	old, err := actionsBudget(as, gh, org)
	if err != nil {
		return "", err
	}
	if old == nil {
		return "", errors.Newf("%s has no Actions budget on GitHub to change", org)
	}
	if old.GetBudgetAmount() == dollars {
		return "it stood at that", nil
	}
	changed, err := gh.UpdateABudgetForAnOrganization(ctx, &protocol.GitHubUpdateABudgetForAnOrganizationRequest{Namespace: auth.NamespaceSystem, Org: org, BudgetId: old.GetId(), BudgetAmount: dollars})
	if err := saidNo(err, changed); err != nil {
		return "", errors.Wrapf(err, "GitHub did not change the Actions budget of %s; the one of $%d stands", org, old.GetBudgetAmount())
	}
	return "changed where it stands", nil
}

// 「[Opus 5.5] sayMonthMax is ROOT saying what an organization's Actions may be billed a month: GitHub's own budget.」
func (s *QNTXServer) sayMonthMax(ctx context.Context, gh usageAsker, org string, dollars int64) error {
	s.usage.mu.Lock()
	var installation int64
	for _, owner := range s.usage.owners {
		if owner.name == org && !owner.person {
			installation = owner.installation
		}
	}
	s.usage.mu.Unlock()
	if installation == 0 {
		return errors.Newf("%s is no organization whose bill this node reads", org)
	}
	s.usage.budgeting.Lock()
	defer s.usage.budgeting.Unlock()
	how, err := setMonthMax(ctx, gh, installation, org, dollars)
	if err != nil {
		return err
	}
	s.usage.mu.Lock()
	for i := range s.usage.owners {
		if s.usage.owners[i].name == org {
			s.usage.owners[i].max, s.usage.owners[i].hasMax = float64(dollars), true
		}
	}
	s.usage.mu.Unlock()
	s.logger.Named("usage").Infow("The Actions budget of an organization was said", "org", org, "dollars", dollars, "how", how)
	return nil
}
