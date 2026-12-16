package cost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// PriceFetcher retrieves live cloud instance offers.
type PriceFetcher interface {
	Fetch(ctx context.Context) ([]InstanceOffer, error)
}

// FetcherFunc adapts a function to PriceFetcher.
type FetcherFunc func(ctx context.Context) ([]InstanceOffer, error)

func (f FetcherFunc) Fetch(ctx context.Context) ([]InstanceOffer, error) {
	return f(ctx)
}

// CachedFetcher wraps a PriceFetcher with an in-memory TTL cache. On refresh
// errors, it falls back to any previously cached offers and applies a short
// negative-cache backoff so repeated callers (and benchmarks) don't hammer
// unreachable endpoints.
type CachedFetcher struct {
	inner      PriceFetcher
	ttl        time.Duration
	errBackoff time.Duration
	now        func() time.Time

	mu        sync.Mutex
	offers    []InstanceOffer
	fetchedAt time.Time
	lastErr   error
	lastTryAt time.Time
}

// NewCachedFetcher creates a caching wrapper around inner with the given TTL.
func NewCachedFetcher(inner PriceFetcher, ttl time.Duration) *CachedFetcher {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &CachedFetcher{
		inner:      inner,
		ttl:        ttl,
		errBackoff: time.Minute,
		now:        time.Now,
	}
}

// Fetch returns cached offers when fresh, otherwise queries the inner fetcher.
func (c *CachedFetcher) Fetch(ctx context.Context) ([]InstanceOffer, error) {
	if c == nil || c.inner == nil {
		return nil, errors.New("cost: nil fetcher")
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if len(c.offers) > 0 && now.Sub(c.fetchedAt) < c.ttl {
		return append([]InstanceOffer(nil), c.offers...), nil
	}
	if c.lastErr != nil && now.Sub(c.lastTryAt) < c.errBackoff {
		if len(c.offers) > 0 {
			return append([]InstanceOffer(nil), c.offers...), nil
		}
		return nil, c.lastErr
	}

	offers, err := c.inner.Fetch(ctx)
	c.lastTryAt = now
	if err != nil {
		c.lastErr = err
		if len(c.offers) > 0 {
			return append([]InstanceOffer(nil), c.offers...), nil
		}
		return nil, err
	}

	c.lastErr = nil
	c.fetchedAt = now
	c.offers = append([]InstanceOffer(nil), offers...)
	return append([]InstanceOffer(nil), c.offers...), nil
}

// CombinedFetcher queries multiple provider fetchers concurrently and
// aggregates any offers returned. It fails only if all fetchers fail and
// produce no offers.
type CombinedFetcher struct {
	fetchers []PriceFetcher
}

// NewCombinedFetcher creates a fetcher combining public Azure and AWS pricing
// sources with short HTTP timeouts.
func NewCombinedFetcher(fetchers ...PriceFetcher) *CombinedFetcher {
	if len(fetchers) == 0 {
		client := &http.Client{Timeout: 1200 * time.Millisecond}
		fetchers = []PriceFetcher{
			NewAzureRetailFetcher(client, ""),
			NewAWSSpotFetcher(client, ""),
		}
	}
	return &CombinedFetcher{fetchers: fetchers}
}

// Fetch runs all configured provider fetchers concurrently and merges results.
func (c *CombinedFetcher) Fetch(ctx context.Context) ([]InstanceOffer, error) {
	if len(c.fetchers) == 0 {
		return nil, errors.New("cost: no fetchers configured")
	}
	type result struct {
		offers []InstanceOffer
		err    error
	}
	ch := make(chan result, len(c.fetchers))
	for _, f := range c.fetchers {
		go func(pf PriceFetcher) {
			offers, err := pf.Fetch(ctx)
			ch <- result{offers: offers, err: err}
		}(f)
	}

	var all []InstanceOffer
	var errs []error
	for range c.fetchers {
		r := <-ch
		if r.err != nil {
			errs = append(errs, r.err)
			continue
		}
		all = append(all, r.offers...)
	}
	if len(all) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return all, nil
}

const defaultAzureRetailURL = "https://prices.azure.com/api/retail/prices?$filter=serviceName%20eq%20'Virtual%20Machines'%20and%20armRegionName%20eq%20'eastus'%20and%20priceType%20eq%20'Consumption'&$top=100"

var azureKnownShapes = map[string]struct {
	vcpu  int
	memGB float64
}{
	"Standard_B2s":    {2, 4},
	"Standard_B2ms":   {2, 8},
	"Standard_B4ms":   {4, 16},
	"Standard_D2s_v3": {2, 8},
	"Standard_D4s_v3": {4, 16},
	"Standard_D2s_v5": {2, 8},
	"Standard_D4s_v5": {4, 16},
	"Standard_E2s_v5": {2, 16},
	"Standard_E4s_v5": {4, 32},
	"Standard_F2s_v2": {2, 4},
	"Standard_F4s_v2": {4, 8},
}

// AzureRetailFetcher queries the unauthenticated Azure Retail Prices API.
type AzureRetailFetcher struct {
	client *http.Client
	url    string
}

// NewAzureRetailFetcher constructs an Azure Retail Prices fetcher.
func NewAzureRetailFetcher(client *http.Client, endpoint string) *AzureRetailFetcher {
	if client == nil {
		client = &http.Client{Timeout: 1200 * time.Millisecond}
	}
	if endpoint == "" {
		endpoint = defaultAzureRetailURL
	}
	return &AzureRetailFetcher{client: client, url: endpoint}
}

func (f *AzureRetailFetcher) Fetch(ctx context.Context) ([]InstanceOffer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("azure retail api: http %d", resp.StatusCode)
	}

	var payload struct {
		Items []struct {
			ArmRegionName string  `json:"armRegionName"`
			ArmSkuName    string  `json:"armSkuName"`
			SkuName       string  `json:"skuName"`
			ProductName   string  `json:"productName"`
			RetailPrice   float64 `json:"retailPrice"`
			UnitOfMeasure string  `json:"unitOfMeasure"`
		} `json:"Items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	byKey := map[string]*InstanceOffer{}
	for _, item := range payload.Items {
		prodLower := strings.ToLower(item.ProductName)
		skuLower := strings.ToLower(item.SkuName)
		if item.RetailPrice <= 0 || strings.Contains(prodLower, "windows") {
			continue
		}
		if strings.Contains(skuLower, "low priority") {
			continue
		}
		if item.UnitOfMeasure != "" && item.UnitOfMeasure != "1 Hour" {
			continue
		}
		shape, ok := azureKnownShapes[item.ArmSkuName]
		if !ok {
			continue
		}
		region := item.ArmRegionName
		if region == "" {
			region = "eastus"
		}
		key := item.ArmSkuName + "@" + region
		offer, exists := byKey[key]
		if !exists {
			offer = &InstanceOffer{
				Provider:     "azure",
				InstanceType: item.ArmSkuName,
				Region:       region,
				VCPU:         shape.vcpu,
				MemGB:        shape.memGB,
				Available:    true,
			}
			byKey[key] = offer
		}
		if strings.Contains(skuLower, "spot") {
			if offer.SpotPerHr == 0 || item.RetailPrice < offer.SpotPerHr {
				offer.SpotPerHr = item.RetailPrice
			}
		} else {
			if offer.OnDemandPerHr == 0 || item.RetailPrice < offer.OnDemandPerHr {
				offer.OnDemandPerHr = item.RetailPrice
			}
		}
	}

	out := make([]InstanceOffer, 0, len(byKey))
	for _, o := range byKey {
		if o.OnDemandPerHr > 0 || o.SpotPerHr > 0 {
			out = append(out, *o)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("azure retail api: no matching VM offers parsed")
	}
	return out, nil
}

const defaultAWSSpotURL = "https://spot-bid-advisor.s3.amazonaws.com/spot-advisor-data.json"

// AWSSpotFetcher queries the public AWS EC2 Spot Advisor feed to compute
// live spot discount rates over baseline AWS on-demand prices.
type AWSSpotFetcher struct {
	client *http.Client
	url    string
}

// NewAWSSpotFetcher constructs an AWS Spot Advisor fetcher.
func NewAWSSpotFetcher(client *http.Client, endpoint string) *AWSSpotFetcher {
	if client == nil {
		client = &http.Client{Timeout: 1200 * time.Millisecond}
	}
	if endpoint == "" {
		endpoint = defaultAWSSpotURL
	}
	return &AWSSpotFetcher{client: client, url: endpoint}
}

func (f *AWSSpotFetcher) Fetch(ctx context.Context) ([]InstanceOffer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("aws spot advisor: http %d", resp.StatusCode)
	}

	var payload struct {
		InstanceTypes map[string]struct {
			Cores int     `json:"cores"`
			RAMGB float64 `json:"ram_gb"`
		} `json:"instance_types"`
		SpotAdvisor map[string]struct {
			Linux map[string]struct {
				Savings int `json:"s"`
			} `json:"Linux"`
		} `json:"spot_advisor"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	baseOnDemand := map[string]float64{}
	for _, o := range defaultCatalog() {
		if o.Provider == "aws" {
			baseOnDemand[o.InstanceType] = o.OnDemandPerHr
		}
	}

	var out []InstanceOffer
	for region, osMap := range payload.SpotAdvisor {
		if region != "us-east-1" && region != "us-west-2" && region != "eu-west-1" {
			continue
		}
		for instType, adv := range osMap.Linux {
			onDemand, ok := baseOnDemand[instType]
			if !ok {
				continue
			}
			spec, ok := payload.InstanceTypes[instType]
			if !ok || spec.Cores <= 0 || spec.RAMGB <= 0 {
				continue
			}
			savings := adv.Savings
			if savings < 0 {
				savings = 0
			}
			if savings > 90 {
				savings = 90
			}
			spot := onDemand * (1 - float64(savings)/100.0)
			out = append(out, InstanceOffer{
				Provider:      "aws",
				InstanceType:  instType,
				Region:        region,
				VCPU:          spec.Cores,
				MemGB:         spec.RAMGB,
				OnDemandPerHr: onDemand,
				SpotPerHr:     spot,
				Available:     true,
			})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("aws spot advisor: no matching offers parsed")
	}
	return out, nil
}

// mergeOffers overlays live offers onto a baseline catalog by
// (provider, instanceType, region), preserving baseline fields when a live
// feed only updates one pricing tier (e.g. spot-only or on-demand-only).
func mergeOffers(base, live []InstanceOffer) []InstanceOffer {
	if len(live) == 0 {
		return base
	}
	type key struct{ provider, inst, region string }
	out := make([]InstanceOffer, len(base))
	copy(out, base)
	idx := make(map[key]int, len(out))
	for i, o := range out {
		idx[key{o.Provider, o.InstanceType, o.Region}] = i
	}
	for _, lo := range live {
		k := key{lo.Provider, lo.InstanceType, lo.Region}
		if pos, ok := idx[k]; ok {
			merged := out[pos]
			if lo.OnDemandPerHr > 0 {
				merged.OnDemandPerHr = lo.OnDemandPerHr
			}
			if lo.SpotPerHr > 0 {
				merged.SpotPerHr = lo.SpotPerHr
			}
			if lo.VCPU > 0 {
				merged.VCPU = lo.VCPU
			}
			if lo.MemGB > 0 {
				merged.MemGB = lo.MemGB
			}
			if merged.OnDemandPerHr > 0 && merged.SpotPerHr > merged.OnDemandPerHr {
				merged.SpotPerHr = 0
			}
			merged.Available = lo.Available
			out[pos] = merged
		} else {
			idx[k] = len(out)
			out = append(out, lo)
		}
	}
	return out
}
