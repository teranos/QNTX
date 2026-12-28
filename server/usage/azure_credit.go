package usage

// 「[Fable 5.2] Noted on the 200: that makes the cost tracking matter now, so I'm checking why Q shows Azure at 0 while Azure itself lists half a cent.」
// "yeh, if you could at least give me something workable for this, like in preparation of letting the toerh agent do its thing"
// 「[Fable 5.2] The credit Azure gave, what each resource group took of it, and what its free services were worth.」

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] Where Azure lists what it charges for anything, to anybody who asks. A var so a test points it at a stand-in.」
var azurePrices = "https://prices.azure.com"

const (
	azureBillingAPI     = "2024-04-01"
	azureConsumptionAPI = "2023-05-01"
	// 「[Fable 5.2] How a meter is named while what it counts is free.」
	azureFree = " - Free"
	// 「[Fable 5.2] A price is asked again after a day.」
	azurePriceStands = 24 * time.Hour
)

// 「[Fable 5.2] Credit is what a cloud gave to spend before it bills anybody: how much, what is left of it, and when it ends.」
type Credit struct {
	Of   float64 `json:"of"`
	Left float64 `json:"left"`
	Ends string  `json:"ends"`
}

// "Free services until 27 Dec  NN $"
// "NN being the amount we got for free in total out of this"
// "and tapping it, shows you what services and how much each"
// 「[Fable 5.2] Each service at the price Azure lists for the same when paid; Until is the last day Azure has said.」
type Free struct {
	Worth    float64       `json:"worth"`
	Until    string        `json:"until"`
	Services []FreeService `json:"services"`
}

type FreeService struct {
	Name  string  `json:"name"`
	Worth float64 `json:"worth"`
}

type azureAmount struct {
	Currency string  `json:"currency"`
	Value    float64 `json:"value"`
}

func (a azureAmount) dollars(of string) (float64, error) {
	if a.Currency != "USD" {
		return 0, errors.Newf("Azure says %s in %q, and not in dollars", of, a.Currency)
	}
	return a.Value, nil
}

// 「[Fable 5.2] azureCredit is the credit of the billing profile that pays the subscription, and when it began; none where none stands.」
func azureCredit(ask func(string, any) error, subscription string, now time.Time) (*Credit, time.Time, error) {
	var billed struct {
		Properties struct {
			Profile string `json:"billingProfileId"`
		} `json:"properties"`
	}
	if err := ask(subscription+"/providers/Microsoft.Billing/billingProperty/default?api-version="+azureBillingAPI, &billed); err != nil {
		return nil, time.Time{}, errors.Wrap(err, "who pays the subscription was not read")
	}
	profile := billed.Properties.Profile
	if profile == "" {
		return nil, time.Time{}, nil
	}
	if !strings.HasPrefix(profile, "/providers/Microsoft.Billing/") {
		return nil, time.Time{}, errors.Newf("Azure names the billing profile %s, which is no path of its own", profile)
	}
	at := azureManagement + profile + "/providers/Microsoft.Consumption/"
	var lots struct {
		Value []struct {
			Properties struct {
				Original azureAmount `json:"originalAmount"`
				Began    time.Time   `json:"startDate"`
				Ends     time.Time   `json:"expirationDate"`
			} `json:"properties"`
		} `json:"value"`
	}
	if err := ask(at+"lots?api-version="+azureConsumptionAPI, &lots); err != nil {
		return nil, time.Time{}, errors.Wrap(err, "the credit Azure gave was not read")
	}
	credit, began := Credit{}, time.Time{}
	var ends time.Time
	for _, lot := range lots.Value {
		one := lot.Properties
		if !one.Ends.After(now) {
			continue
		}
		given, err := one.Original.dollars("a credit")
		if err != nil {
			return nil, time.Time{}, err
		}
		credit.Of += given
		if began.IsZero() || one.Began.Before(began) {
			began = one.Began
		}
		if ends.IsZero() || one.Ends.Before(ends) {
			ends = one.Ends
		}
	}
	if ends.IsZero() {
		return nil, time.Time{}, nil
	}
	var balance struct {
		Properties struct {
			Summary struct {
				Estimated azureAmount `json:"estimatedBalance"`
			} `json:"balanceSummary"`
		} `json:"properties"`
	}
	if err := ask(at+"credits/balanceSummary?api-version="+azureConsumptionAPI, &balance); err != nil {
		return nil, time.Time{}, errors.Wrap(err, "what is left of the credit was not read")
	}
	left, err := balance.Properties.Summary.Estimated.dollars("what is left of the credit")
	if err != nil {
		return nil, time.Time{}, err
	}
	credit.Left, credit.Ends = left, ends.UTC().Format(time.RFC3339)
	return &credit, began.UTC(), nil
}

// 「[Fable 5.2] azureFreeOf is one thing Azure counted and did not charge: the meter it would be on when paid, and where.」
type azureFreeOf struct{ Product, Meter, Location, Unit string }

// 「[Fable 5.2] azureParts is each resource group's part of the charges since a day, and what was counted on meters named free.」
func azureParts(charges []azureCharge, since, now time.Time) ([]CloudProject, map[azureFreeOf]float64, time.Time, error) {
	yesterday := Began(Day, now).AddDate(0, 0, -1)
	groups, free, last := map[string]*CloudProject{}, map[azureFreeOf]float64{}, time.Time{}
	for _, one := range charges {
		day := one.Date.UTC().Truncate(24 * time.Hour)
		if day.After(last) {
			last = day
		}
		if meter, isFree := strings.CutSuffix(one.Meter, azureFree); isFree {
			free[azureFreeOf{Product: one.Product, Meter: meter, Location: one.Location, Unit: one.Unit}] += one.Quantity
		}
		if one.Group == "" || day.Before(since.UTC().Truncate(24*time.Hour)) {
			continue
		}
		dollars, err := one.dollars()
		if err != nil {
			return nil, nil, time.Time{}, err
		}
		// 「[Fable 5.2] Azure says one group as Z and as z.」
		name := strings.ToLower(one.Group)
		group := groups[name]
		if group == nil {
			group = &CloudProject{Name: name}
			groups[name] = group
		}
		group.Cost += dollars
		if day.Equal(yesterday) {
			group.PerDay += dollars
		}
	}
	projects := make([]CloudProject, 0, len(groups))
	for _, group := range groups {
		projects = append(projects, *group)
	}
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].Cost != projects[j].Cost {
			return projects[i].Cost > projects[j].Cost
		}
		return projects[i].Name < projects[j].Name
	})
	return projects, free, last, nil
}

type azurePriced struct {
	price float64
	at    time.Time
}

// 「[Fable 5.2] azureFreeWorth is what was free at the price Azure lists for the same when paid. A service whose price was not」
// 「[Fable 5.2] read is left out, and why is returned beside what the others were worth.」
func (s *Usage) azureFreeWorth(ctx context.Context, free map[azureFreeOf]float64, last, now time.Time) (*Free, error) {
	if len(free) == 0 {
		return nil, nil
	}
	said := Free{Until: last.Format(time.RFC3339), Services: []FreeService{}}
	worth := map[string]float64{}
	var notRead error
	for of, quantity := range free {
		price, err := s.azurePrice(ctx, of, now)
		if err != nil {
			if notRead == nil {
				notRead = err
			}
			continue
		}
		worth[of.Meter] += quantity * price
	}
	for name, dollars := range worth {
		said.Services = append(said.Services, FreeService{Name: name, Worth: dollars})
		said.Worth += dollars
	}
	sort.Slice(said.Services, func(i, j int) bool {
		if said.Services[i].Worth != said.Services[j].Worth {
			return said.Services[i].Worth > said.Services[j].Worth
		}
		return said.Services[i].Name < said.Services[j].Name
	})
	return &said, notRead
}

// 「[Fable 5.2] azurePrice is what Azure lists for one unit of a meter in a region, in dollars: its first tier, which every amount begins on.」
func (s *Usage) azurePrice(ctx context.Context, of azureFreeOf, now time.Time) (float64, error) {
	s.cloudsMu.Lock()
	kept, known := s.azurePriced[of]
	s.cloudsMu.Unlock()
	if known && now.Sub(kept.at) < azurePriceStands {
		return kept.price, nil
	}
	quoted := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	filter := "priceType eq 'Consumption' and armRegionName eq " + quoted(of.Location) + " and productName eq " + quoted(of.Product) + " and meterName eq " + quoted(of.Meter)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, azurePrices+"/api/retail/prices?"+url.Values{"$filter": {filter}}.Encode(), nil)
	if err != nil {
		return 0, errors.Wrapf(err, "the node could not ask %s", azurePrices)
	}
	var listed struct {
		Items []struct {
			Price    float64 `json:"retailPrice"`
			From     float64 `json:"tierMinimumUnits"`
			Unit     string  `json:"unitOfMeasure"`
			Currency string  `json:"currencyCode"`
		} `json:"Items"`
	}
	if err := usageAsk(req, &listed); err != nil {
		return 0, errors.Wrapf(err, "the price of %s in %s was not read", of.Meter, of.Location)
	}
	price, found := 0.0, false
	for _, item := range listed.Items {
		if item.From != 0 {
			continue
		}
		if item.Currency != "USD" || item.Unit != of.Unit {
			return 0, errors.Newf("Azure lists %s in %s per %q in %q, and counted it per %q", of.Meter, of.Location, item.Unit, item.Currency, of.Unit)
		}
		if found && item.Price != price {
			return 0, errors.Newf("Azure lists %s of %s in %s at %v and at %v", of.Meter, of.Product, of.Location, price, item.Price)
		}
		price, found = item.Price, true
	}
	if !found {
		return 0, errors.Newf("Azure lists no price for %s of %s in %s", of.Meter, of.Product, of.Location)
	}
	s.cloudsMu.Lock()
	if s.azurePriced == nil {
		s.azurePriced = map[azureFreeOf]azurePriced{}
	}
	s.azurePriced[of] = azurePriced{price: price, at: now}
	s.cloudsMu.Unlock()
	return price, nil
}
