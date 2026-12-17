package server

import (
	"context"
	"net/http"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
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

// 「[Opus 5.5] setMonthMax is GitHub stopping an organization's Actions at dollars a month from now on. GitHub's own」
// 「[Opus 5.5] description says the App may not change a budget where it stands (enabledForGitHubApps: false): changed」
// 「[Opus 5.5] there, it is; refused as the App, it is made anew with the old one's settings, and the old one is taken」
// 「[Opus 5.5] away after, so the organization is never without one. It says how it was done.」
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
	changed, err := gh.UpdateABudgetForAnOrganization(as, &protocol.GitHubUpdateABudgetForAnOrganizationRequest{Org: org, BudgetId: old.GetId(), BudgetAmount: dollars})
	if err := saidNo(err, changed); err == nil {
		return "changed where it stands", nil
	} else if refused := answeredTo(changed, http.MethodPatch); refused != http.StatusForbidden && refused != http.StatusNotFound {
		return "", errors.Wrapf(err, "GitHub did not change the Actions budget of %s", org)
	}
	// 「[Opus 5.5] GitHub answered the App's PATCH of the budget it had just listed with 404 Not found. (sbvh-nl,」
	// 「[Opus 5.5] 2026-12-17): that is GitHub not letting the App there, as a 403 would be.」
	stops := old.GetPreventFurtherUsage()
	made, err := gh.CreateABudgetForAnOrganization(as, &protocol.GitHubCreateABudgetForAnOrganizationRequest{
		Org: org, BudgetAmount: dollars, PreventFurtherUsage: &stops, BudgetAlerting: old.GetBudgetAlerting(),
		BudgetScope: old.GetBudgetScope(), BudgetEntityName: old.GetBudgetEntityName(), BudgetType: old.GetBudgetType(), BudgetProductSku: old.GetBudgetProductSku(),
	})
	if err := saidNo(err, made); err != nil {
		return "", errors.Wrapf(err, "GitHub did not let the App change the Actions budget of %s, nor make a new one; the one of $%d stands", org, old.GetBudgetAmount())
	}
	gone, err := gh.DeleteABudgetForAnOrganization(as, &protocol.GitHubDeleteABudgetForAnOrganizationRequest{Org: org, BudgetId: old.GetId()})
	if err := saidNo(err, gone); err != nil {
		return "", errors.Wrapf(err, "the Actions budget of %s of $%d is made, and the old one of $%d, which stops Actions first, was not taken away", org, dollars, old.GetBudgetAmount())
	}
	return "made anew, the old one taken away", nil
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
