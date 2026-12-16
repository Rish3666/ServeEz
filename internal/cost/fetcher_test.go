package cost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rish3666/ServeEz/internal/api"
)

func TestEngineFallsBackWhenFetcherFails(t *testing.T) {
	failFetcher := FetcherFunc(func(context.Context) ([]InstanceOffer, error) {
		return nil, errors.New("upstream unavailable")
	})
	e := NewWithFetcher(PriceCatalog{Offers: defaultCatalog()}, failFetcher)
	rep, err := e.Compare(context.Background(), api.CostCompareRequest{VCPU: 4, MemGB: 16})
	if err != nil {
		t.Fatalf("expected fallback to succeed, got %v", err)
	}
	if len(rep.Providers) != 3 {
		t.Fatalf("expected 3 providers from fallback catalog, got %d", len(rep.Providers))
	}
}

func TestEngineMergesLiveOffersWithCatalog(t *testing.T) {
	live := FetcherFunc(func(context.Context) ([]InstanceOffer, error) {
		return []InstanceOffer{
			{
				Provider:      "aws",
				InstanceType:  "c5.xlarge",
				Region:        "us-east-1",
				VCPU:          4,
				MemGB:         8,
				OnDemandPerHr: 0.05,
				SpotPerHr:     0.01,
				Available:     true,
			},
		}, nil
	})
	e := NewWithFetcher(PriceCatalog{Offers: defaultCatalog()}, live)
	rep, err := e.Compare(context.Background(), api.CostCompareRequest{VCPU: 4, MemGB: 8, Region: "us-east-1"})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if rep.Best == nil || rep.Best.Provider != "aws" || rep.Best.InstanceType != "c5.xlarge" {
		t.Fatalf("expected live aws c5.xlarge to win, got %+v", rep.Best)
	}
	if len(rep.Providers) != 3 {
		t.Fatalf("expected all 3 providers via merge fallback, got %d", len(rep.Providers))
	}
}

func TestCachedFetcherTTLAndStaleFallback(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	now := time.Now()

	inner := FetcherFunc(func(context.Context) ([]InstanceOffer, error) {
		calls.Add(1)
		if fail.Load() {
			return nil, errors.New("boom")
		}
		return []InstanceOffer{{
			Provider: "gcp", InstanceType: "e2-standard-4", Region: "us-east1",
			VCPU: 4, MemGB: 16, OnDemandPerHr: 0.11, SpotPerHr: 0.03, Available: true,
		}}, nil
	})

	cf := NewCachedFetcher(inner, time.Hour)
	cf.now = func() time.Time { return now }

	if _, err := cf.Fetch(context.Background()); err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	if _, err := cf.Fetch(context.Background()); err != nil {
		t.Fatalf("cached fetch: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 inner call within TTL, got %d", got)
	}

	// Expire TTL and fail refresh: stale cache should be returned.
	now = now.Add(2 * time.Hour)
	fail.Store(true)
	offers, err := cf.Fetch(context.Background())
	if err != nil {
		t.Fatalf("expected stale cache fallback on error, got %v", err)
	}
	if len(offers) != 1 || offers[0].Provider != "gcp" {
		t.Fatalf("unexpected stale offers: %+v", offers)
	}
}

func TestAzureAndAWSPublicFetchers(t *testing.T) {
	azSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Items":[
			{"armRegionName":"eastus","armSkuName":"Standard_D4s_v5","skuName":"D4s v5","productName":"Virtual Machines Dsv5 Series","retailPrice":0.16,"unitOfMeasure":"1 Hour"},
			{"armRegionName":"eastus","armSkuName":"Standard_D4s_v5","skuName":"D4s v5 Spot","productName":"Virtual Machines Dsv5 Series","retailPrice":0.04,"unitOfMeasure":"1 Hour"}
		]}`))
	}))
	t.Cleanup(azSrv.Close)

	awsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"instance_types":{"m5.xlarge":{"cores":4,"ram_gb":16}},
			"spot_advisor":{"us-east-1":{"Linux":{"m5.xlarge":{"s":72}}}}
		}`))
	}))
	t.Cleanup(awsSrv.Close)

	combined := NewCombinedFetcher(
		NewAzureRetailFetcher(azSrv.Client(), azSrv.URL),
		NewAWSSpotFetcher(awsSrv.Client(), awsSrv.URL),
		FetcherFunc(func(context.Context) ([]InstanceOffer, error) {
			return nil, errors.New("partial failure")
		}),
	)

	offers, err := combined.Fetch(context.Background())
	if err != nil {
		t.Fatalf("combined fetch: %v", err)
	}
	if len(offers) != 2 {
		t.Fatalf("expected 2 live offers, got %d: %+v", len(offers), offers)
	}
}
