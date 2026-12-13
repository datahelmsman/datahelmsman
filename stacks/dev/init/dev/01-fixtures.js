const dev = db.getSiblingDB("mymongo_dev");

dev.sample.insertMany([
  {
    _id: 1,
    name: "Ada Lovelace",
    role: "engineer",
    active: true,
    createdAt: new Date("2026-01-01T08:00:00Z"),
    tags: ["go", "mongodb"],
  },
  {
    _id: 2,
    name: "Grace Hopper",
    role: "operator",
    active: true,
    createdAt: new Date("2026-01-02T09:30:00Z"),
    tags: ["debugging", "databases"],
  },
  {
    _id: 3,
    name: "Margaret Hamilton",
    role: "architect",
    active: false,
    createdAt: new Date("2026-01-03T11:15:00Z"),
    tags: ["systems", "reliability"],
  },
]);

dev.large_documents.insertOne({
  _id: "one-megabyte-document",
  description: "Phase 0 rendering fixture",
  payload: "x".repeat(1024 * 1024),
});

const events = dev.large_collection;
const batchSize = 1000;
for (let start = 0; start < 100000; start += batchSize) {
  const batch = [];
  for (let offset = 0; offset < batchSize; offset += 1) {
    const sequence = start + offset;
    batch.push({
      _id: sequence,
      sequence,
      category: `category-${sequence % 10}`,
      message: `Development event ${sequence}`,
      createdAt: new Date(2026, 0, 1, 0, 0, sequence),
    });
  }
  events.insertMany(batch, { ordered: false });
}
