DROP INDEX idx_blogs_dataset;
-- SQLite cannot drop a column on very old versions; recreate without dataset.
CREATE TABLE blogs_no_dataset (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    url TEXT NOT NULL UNIQUE,
    feed_url TEXT,
    scrape_selector TEXT,
    last_scanned TIMESTAMP
);
INSERT INTO blogs_no_dataset SELECT id, name, url, feed_url, scrape_selector, last_scanned FROM blogs;
DROP TABLE blogs;
ALTER TABLE blogs_no_dataset RENAME TO blogs;
