package netbox

// MECHANIZE FORK: tests for the netbox_vlan_extended resource

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/fbreckle/go-netbox/netbox/client/ipam"
	"github.com/fbreckle/go-netbox/netbox/models"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// mechanizeFakePrefixServer serves a prefix list for one VLAN and answers each
// prefix DELETE with the status configured in deleteStatus. It records which
// prefix IDs were deleted.
type mechanizeFakePrefixServer struct {
	deleteStatus map[int64]int

	mu      sync.Mutex
	deleted []int64
}

func (f *mechanizeFakePrefixServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const listPath = "/api/ipam/prefixes/"
	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodGet && r.URL.Path == listPath {
		results := []map[string]interface{}{}
		for id := range f.deleteStatus {
			results = append(results, map[string]interface{}{
				"id":     id,
				"prefix": fmt.Sprintf("10.0.%d.0/24", id),
			})
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"count":    len(results),
			"next":     nil,
			"previous": nil,
			"results":  results,
		})
		return
	}

	if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, listPath) {
		idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, listPath), "/")
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			http.Error(w, `{"detail": "bad id"}`, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.deleted = append(f.deleted, id)
		f.mu.Unlock()

		status := f.deleteStatus[id]
		w.WriteHeader(status)
		if status != http.StatusNoContent {
			fmt.Fprint(w, `{"detail": "error"}`)
		}
		return
	}

	http.Error(w, `{"detail": "unexpected request"}`, http.StatusNotImplemented)
}

func mechanizeFakePrefixState(t *testing.T, fake *mechanizeFakePrefixServer) *providerState {
	t.Helper()
	ts := httptest.NewServer(fake)
	t.Cleanup(ts.Close)

	cfg := Config{APIToken: "test-token", ServerURL: ts.URL}
	client, err := cfg.Client()
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}
	return &providerState{NetBoxAPI: client}
}

// A prefix that disappears between the list and the delete (for example because
// Terraform destroys the same prefix as a managed netbox_prefix in the same run)
// must not abort the VLAN destroy: the goal, "prefix is gone", is already met.
func TestMechanizeDeletePrefixesByVlan_toleratesNotFound(t *testing.T) {
	fake := &mechanizeFakePrefixServer{deleteStatus: map[int64]int{
		11: http.StatusNotFound,
		12: http.StatusNoContent,
	}}
	state := mechanizeFakePrefixState(t, fake)

	if err := mechanizeDeletePrefixesByVlan(state, 7); err != nil {
		t.Fatalf("expected a 404 on prefix delete to be tolerated, got: %v", err)
	}
	if len(fake.deleted) != 2 {
		t.Errorf("expected a delete attempt for both prefixes, got %v", fake.deleted)
	}
}

// Any other failure must still abort, so the VLAN delete is not attempted while
// a prefix still references it.
func TestMechanizeDeletePrefixesByVlan_failsOnOtherErrors(t *testing.T) {
	fake := &mechanizeFakePrefixServer{deleteStatus: map[int64]int{
		11: http.StatusForbidden,
	}}
	state := mechanizeFakePrefixState(t, fake)

	err := mechanizeDeletePrefixesByVlan(state, 7)
	if err == nil {
		t.Fatal("expected an error when a prefix delete is rejected, got nil")
	}
	if !strings.Contains(err.Error(), "deleting prefix 11 (vlan 7)") {
		t.Errorf("error does not identify the prefix and vlan: %v", err)
	}
}

func TestAccNetboxVlanExtended_basic(t *testing.T) {
	testName := testAccGetTestName("vlan_ext_basic")
	testVid := acctest.RandIntRange(1000, 4000)
	resource.ParallelTest(t, resource.TestCase{
		Providers:    testAccProviders,
		PreCheck:     func() { testAccPreCheck(t) },
		CheckDestroy: testAccCheckVlanExtendedDestroy,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "netbox_tenant" "test" {
  name = "%[1]s"
}

resource "netbox_vlan_extended" "test" {
  name      = "%[1]s"
  vid       = %[2]d
  tenant_id = netbox_tenant.test.id
  tags      = []
}`, testName, testVid),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("netbox_vlan_extended.test", "name", testName),
					resource.TestCheckResourceAttr("netbox_vlan_extended.test", "vid", strconv.Itoa(testVid)),
					resource.TestCheckResourceAttr("netbox_vlan_extended.test", "status", "active"),
					resource.TestCheckResourceAttrPair("netbox_vlan_extended.test", "tenant_id", "netbox_tenant.test", "id"),
				),
			},
			{
				ResourceName:      "netbox_vlan_extended.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// The prefix is created directly through the API, outside Terraform, so that
// Terraform cannot order its deletion before the VLAN's. Destroy then only
// succeeds if the resource itself removes the prefix first: NetBox refuses to
// delete a VLAN that a prefix still references.
func TestAccNetboxVlanExtended_cascadeDeletesPrefixes(t *testing.T) {
	testName := testAccGetTestName("vlan_ext_cascade")
	testVid := acctest.RandIntRange(1000, 4000)
	testPrefix := fmt.Sprintf("10.%d.%d.0/24", acctest.RandIntRange(0, 255), acctest.RandIntRange(0, 255))
	var prefixID int64

	resource.ParallelTest(t, resource.TestCase{
		Providers: testAccProviders,
		PreCheck:  func() { testAccPreCheck(t) },
		CheckDestroy: func(s *terraform.State) error {
			if err := testAccCheckVlanExtendedDestroy(s); err != nil {
				return err
			}
			return testAccCheckPrefixGone(prefixID)
		},
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "netbox_vlan_extended" "test" {
  name = "%s"
  vid  = %d
  tags = []
}`, testName, testVid),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("netbox_vlan_extended.test", "name", testName),
					testAccCreateUnmanagedPrefixForVlan("netbox_vlan_extended.test", testPrefix, testName, &prefixID),
				),
			},
		},
	})
}

// testAccCreateUnmanagedPrefixForVlan creates a prefix that references the VLAN
// held in state under resourceName, and stores the new prefix's ID in prefixID.
func testAccCreateUnmanagedPrefixForVlan(resourceName, prefix, description string, prefixID *int64) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("resource %s not found in state", resourceName)
		}
		vlanID, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
		if err != nil {
			return fmt.Errorf("vlan id %q is not a number: %w", rs.Primary.ID, err)
		}

		conn := testAccProvider.Meta().(*providerState)
		data := models.WritablePrefix{
			Prefix:      &prefix,
			Status:      "active",
			Description: description,
			Vlan:        &vlanID,
			Tags:        []*models.NestedTag{},
		}
		res, err := conn.Ipam.IpamPrefixesCreate(ipam.NewIpamPrefixesCreateParams().WithData(&data), nil)
		if err != nil {
			return fmt.Errorf("creating unmanaged prefix %s for vlan %d: %w", prefix, vlanID, err)
		}
		*prefixID = res.GetPayload().ID
		return nil
	}
}

func testAccCheckPrefixGone(prefixID int64) error {
	if prefixID == 0 {
		return fmt.Errorf("the unmanaged prefix was never created, so the cascade delete was not exercised")
	}
	conn := testAccProvider.Meta().(*providerState)
	_, err := conn.Ipam.IpamPrefixesRead(ipam.NewIpamPrefixesReadParams().WithID(prefixID), nil)
	if err == nil {
		return fmt.Errorf("prefix (%d) still exists after the vlan was destroyed", prefixID)
	}
	if errresp, ok := err.(*ipam.IpamPrefixesReadDefault); ok && errresp.Code() == http.StatusNotFound {
		return nil
	}
	return err
}

func testAccCheckVlanExtendedDestroy(s *terraform.State) error {
	conn := testAccProvider.Meta().(*providerState)

	for _, rs := range s.RootModule().Resources {
		if rs.Type != "netbox_vlan_extended" {
			continue
		}
		id, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
		if err != nil {
			return fmt.Errorf("vlan id %q is not a number: %w", rs.Primary.ID, err)
		}
		_, err = conn.Ipam.IpamVlansRead(ipam.NewIpamVlansReadParams().WithID(id), nil)
		if err == nil {
			return fmt.Errorf("vlan (%s) still exists", rs.Primary.ID)
		}
		if errresp, ok := err.(*ipam.IpamVlansReadDefault); ok && errresp.Code() == http.StatusNotFound {
			continue
		}
		return err
	}
	return nil
}
