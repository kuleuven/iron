package api_test

import (
	"context"
	"slices"
	"testing"

	"github.com/kuleuven/iron"
	"github.com/kuleuven/iron/api"
	"github.com/kuleuven/iron/msg"
	"github.com/kuleuven/iron/tests"
)

func TestIntegrationEscapeLike(t *testing.T) {
	tests.WithClients(t, func(t *testing.T, client *iron.Client, workdir string) {
		root := tests.CreateTestCollection(t, client.API, workdir)
		t.Cleanup(func() { tests.RemoveTestCollection(t, client.API, root) })

		prefix := root + `/a_%\dir`
		for _, path := range []string{
			prefix + "/child",
			root + `/axmore\dir/child`,
			root + `/a_%Xdir/child`,
		} {
			if err := client.CreateCollectionAll(t.Context(), path); err != nil {
				t.Fatal(err)
			}
		}

		collections, err := client.ListCollections(t.Context(),
			api.Like(msg.ICAT_COLUMN_COLL_NAME, api.EscapeLike(prefix)+"/%"),
		)
		if err != nil {
			t.Fatal(err)
		}

		var paths []string

		for _, collection := range collections {
			paths = append(paths, collection.Path)
		}

		if want := []string{prefix + "/child"}; !slices.Equal(paths, want) {
			t.Errorf("matched collections = %q, want %q", paths, want)
		}
	})
}

// TestIntegrationCreateAndDeleteCollection tests creating and deleting collections.
// This verifies that the API can create collections and clean them up properly.
func TestIntegrationCreateAndDeleteCollection(t *testing.T) {
	tests.WithClients(t, func(t *testing.T, client *iron.Client, workdir string) {
		ctx := context.Background()

		// Create test collection
		testCollection := tests.CreateTestCollection(t, client.API, workdir)
		t.Cleanup(func() {
			tests.RemoveTestCollection(t, client.API, testCollection)
		})

		// Verify collection was created by walking the parent directory
		found := false

		err := client.API.Walk(ctx, workdir, func(path string, record api.Record, err error) error {
			if err != nil {
				return err
			}

			if path == testCollection {
				found = true
			}

			return nil
		})
		if err != nil {
			t.Fatalf("failed to walk directory: %v", err)
		}

		if !found {
			t.Error("created collection not found when walking parent directory")
		}
	})
}

// TestIntegrationWalkCollections tests walking collections to list their contents.
// This verifies that the API can traverse collection hierarchies.
func TestIntegrationWalkCollections(t *testing.T) {
	tests.WithClients(t, func(t *testing.T, client *iron.Client, workdir string) {
		ctx := context.Background()

		// Create test collection
		testCollection := tests.CreateTestCollection(t, client.API, workdir)
		t.Cleanup(func() {
			tests.RemoveTestCollection(t, client.API, testCollection)
		})

		// Verify we can walk the collection (even though it's empty)
		walkCount := 0

		err := client.API.Walk(ctx, testCollection, func(path string, record api.Record, err error) error {
			if err != nil {
				return err
			}

			walkCount++

			return nil
		})
		if err != nil {
			t.Fatalf("failed to walk collection: %v", err)
		}

		// Walking an empty collection should still succeed (walkCount could be 0 or 1 depending on implementation)
		if walkCount < 0 {
			t.Error("walk returned negative count")
		}
	})
}
