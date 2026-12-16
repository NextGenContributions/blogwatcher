package storage

import (
	"context"
	"path/filepath"
	"testing"

	sq "github.com/Masterminds/squirrel"
	"github.com/stretchr/testify/require"

	"github.com/NextGenContributions/blogwatcher/internal/model"
	"github.com/NextGenContributions/blogwatcher/internal/storage/migrations"
)

func TestArticleMetadataRoundTripAndNullDefaults(t *testing.T) {
	ctx := context.Background()
	db, err := OpenDatabase(ctx, filepath.Join(t.TempDir(), "blogwatcher.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	blog, err := db.AddBlog(ctx, model.Blog{Name: "Test", URL: "https://example.com"})
	require.NoError(t, err)

	plain, err := db.AddArticle(ctx, model.Article{BlogID: blog.ID, Title: "Plain", URL: "https://example.com/plain"})
	require.NoError(t, err)

	var descriptionIsNull, keywordsIsNull bool
	err = db.conn.QueryRowContext(ctx,
		`SELECT description IS NULL, keywords IS NULL FROM articles WHERE id = ?`, plain.ID,
	).Scan(&descriptionIsNull, &keywordsIsNull)
	require.NoError(t, err)
	require.True(t, descriptionIsNull, "disabled metadata description should be stored as NULL")
	require.True(t, keywordsIsNull, "disabled metadata keywords should be stored as NULL")

	metadata, err := db.AddArticle(ctx, model.Article{
		BlogID: blog.ID, Title: "Metadata", URL: "https://example.com/metadata",
		Description: "Complete description.", Keywords: "go,rss",
	})
	require.NoError(t, err)
	fetched, err := db.GetArticle(ctx, metadata.ID)
	require.NoError(t, err)
	require.NotNil(t, fetched)
	require.Equal(t, "Complete description.", fetched.Description)
	require.Equal(t, "go,rss", fetched.Keywords)

	_, err = db.AddArticlesBulk(ctx, []model.Article{{
		BlogID: blog.ID, Title: "Bulk", URL: "https://example.com/bulk",
		Description: "Bulk description.", Keywords: "bulk,test",
	}})
	require.NoError(t, err)

	listed, err := db.ListArticles(ctx, false, nil, nil, nil, nil)
	require.NoError(t, err)
	foundBulk := false
	for _, article := range listed {
		if article.URL == "https://example.com/bulk" {
			foundBulk = article.Description == "Bulk description." && article.Keywords == "bulk,test"
		}
	}
	require.True(t, foundBulk, "bulk metadata did not round-trip")
}

func TestArticleMetadataMigrationOnExistingDatabase(t *testing.T) {
	ctx := context.Background()
	db, err := OpenDatabase(ctx, filepath.Join(t.TempDir(), "blogwatcher.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	blog, err := db.AddBlog(ctx, model.Blog{Name: "Legacy", URL: "https://example.com"})
	require.NoError(t, err)
	_, err = db.AddArticle(ctx, model.Article{BlogID: blog.ID, Title: "Existing", URL: "https://example.com/existing"})
	require.NoError(t, err)

	// Simulate a pre-metadata database by removing the new columns.
	_, err = db.conn.ExecContext(ctx, `ALTER TABLE articles DROP COLUMN description`)
	require.NoError(t, err)
	_, err = db.conn.ExecContext(ctx, `ALTER TABLE articles DROP COLUMN keywords`)
	require.NoError(t, err)

	sqlBytes, err := migrations.FS.ReadFile("000004_add_article_metadata.up.sql")
	require.NoError(t, err)
	_, err = db.conn.ExecContext(ctx, string(sqlBytes))
	require.NoError(t, err)

	for _, column := range []string{"keywords", "description"} {
		var count int
		err = db.conn.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('articles') WHERE name = ?`, column,
		).Scan(&count)
		require.NoError(t, err)
		require.Equal(t, 1, count, "expected articles.%s after migration", column)
	}

	article, err := db.AddArticle(ctx, model.Article{
		BlogID: blog.ID, Title: "Migrated", URL: "https://example.com/migrated",
		Description: "Migrated description.", Keywords: "migration,test",
	})
	require.NoError(t, err)
	got, err := db.GetArticle(ctx, article.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "Migrated description.", got.Description)
	require.Equal(t, "migration,test", got.Keywords)

	var count int
	err = sq.Select("COUNT(*)").From("articles").RunWith(db.conn).QueryRowContext(ctx).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 2, count)
}
