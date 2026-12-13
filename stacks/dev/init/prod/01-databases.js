// Seeds the prod_user, prod_article, and prod_docs databases
// with a few collections and a few documents each.
const environment = "prod";

const user = db.getSiblingDB(`${environment}_user`);
user.users.insertMany([
  {
    _id: 1,
    name: "Ada Lovelace",
    email: "ada@example.com",
    role: "engineer",
    active: true,
    createdAt: new Date("2026-01-01T08:00:00Z"),
    tags: ["go", "mongodb"],
  },
  {
    _id: 2,
    name: "Grace Hopper",
    email: "grace@example.com",
    role: "operator",
    active: true,
    createdAt: new Date("2026-01-02T09:30:00Z"),
    tags: ["debugging", "databases"],
  },
  {
    _id: 3,
    name: "Margaret Hamilton",
    email: "margaret@example.com",
    role: "architect",
    active: false,
    createdAt: new Date("2026-01-03T11:15:00Z"),
    tags: ["systems", "reliability"],
  },
]);
user.api_keys.insertMany([
  {
    _id: "key-1",
    userId: 1,
    label: "ci",
    tokenHash: "a3f5d9",
    expiresAt: new Date("2027-01-01T00:00:00Z"),
  },
  {
    _id: "key-2",
    userId: 2,
    label: "backup",
    tokenHash: "7c1e02",
    expiresAt: new Date("2026-06-30T00:00:00Z"),
  },
]);

const article = db.getSiblingDB(`${environment}_article`);
article.articles.insertMany([
  {
    _id: "article-1",
    title: "Getting started with MongoDB",
    slug: "getting-started-with-mongodb",
    categoryId: "category-1",
    authorId: 1,
    tags: ["mongodb", "guide"],
    publishedAt: new Date("2026-02-01T10:00:00Z"),
  },
  {
    _id: "article-2",
    title: "BSON type fidelity in Go",
    slug: "bson-type-fidelity-in-go",
    categoryId: "category-2",
    authorId: 3,
    tags: ["go", "bson"],
    publishedAt: new Date("2026-02-15T12:00:00Z"),
  },
  {
    _id: "article-3",
    title: "Immediate-mode GUIs",
    slug: "immediate-mode-guis",
    categoryId: "category-1",
    authorId: 2,
    tags: ["gio", "gui"],
    publishedAt: null,
  },
]);
article.categories.insertMany([
  {
    _id: "category-1",
    name: "Databases",
    slug: "databases",
  },
  {
    _id: "category-2",
    name: "Programming",
    slug: "programming",
  },
]);

const docs = db.getSiblingDB(`${environment}_docs`);
docs.pages.insertMany([
  {
    _id: "page-1",
    title: "Architecture overview",
    slug: "architecture-overview",
    content: "How the packages fit together.",
    updatedAt: new Date("2026-03-01T09:00:00Z"),
  },
  {
    _id: "page-2",
    title: "Connection management",
    slug: "connection-management",
    content: "Saved connections and the OS keychain.",
    updatedAt: new Date("2026-03-05T14:30:00Z"),
  },
  {
    _id: "page-3",
    title: "Query execution",
    slug: "query-execution",
    content: "Paging, counts, and cancellation.",
    updatedAt: new Date("2026-03-10T16:45:00Z"),
  },
]);
docs.attachments.insertMany([
  {
    _id: "attachment-1",
    pageId: "page-1",
    filename: "packages.png",
    sizeBytes: 48213,
  },
  {
    _id: "attachment-2",
    pageId: "page-2",
    filename: "keyring.svg",
    sizeBytes: 5120,
  },
]);
