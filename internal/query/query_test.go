package query

import "testing"

func TestFastByteSortAndPagination(t *testing.T) {
	t.Parallel()
	rows := []M{
		{"id": "usr_1", "display_name": "Alice", "upload_bytes": "100", "download_bytes": "200", "archived": false, "status": "active", "quota_state": "normal", "_secret": "hidden"},
		{"id": "usr_2", "display_name": "Bob", "upload_bytes": "5000", "download_bytes": "9000", "archived": false, "status": "active", "quota_state": "warning"},
	}
	page := PaginateUsers(rows, Filters{Sort: "bytes", Page: 1, PageSize: 10})
	items := page["items"].([]M)
	if len(items) != 2 || items[0]["id"] != "usr_2" || items[1]["_secret"] != nil {
		t.Fatalf("unexpected sorted/cleaned page: %v", page)
	}
	counts := page["attention_counts"].(M)
	if counts["quota_warning"] != 1 {
		t.Fatalf("expected 1 quota_warning, got %v", counts)
	}
}
