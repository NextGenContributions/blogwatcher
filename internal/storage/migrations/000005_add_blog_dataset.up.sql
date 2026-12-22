ALTER TABLE blogs ADD COLUMN dataset TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_blogs_dataset ON blogs(dataset);
