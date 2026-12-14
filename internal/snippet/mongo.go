package snippet

import (
	"fmt"
	"strconv"
)

// MongoSpec is a collection query. The JSON fields are MongoDB Extended JSON
// text (relaxed form), empty when not used; the drivers parse them, so ObjectIds,
// dates and the other BSON types survive.
type MongoSpec struct {
	Database, Collection string
	// Filter, Projection and Sort are JSON objects.
	Filter, Projection, Sort string
	// Pipeline is a JSON array; when set the snippet aggregates instead of find.
	Pipeline string
	// Limit is the number of documents to read, 0 for all.
	Limit int64
}

// Mongo renders the query as a program in the given language; ok is false for
// an unknown language.
func Mongo(language string, spec MongoSpec) (code string, ok bool) {
	switch language {
	case Go:
		return mongoGo(spec), true
	case Java:
		return mongoJava(spec), true
	case Python:
		return mongoPython(spec), true
	case PHP:
		return mongoPHP(spec), true
	case TypeScript:
		return mongoNode(spec, true), true
	case JavaScript:
		return mongoNode(spec, false), true
	}
	return "", false
}

func mongoGo(spec MongoSpec) string {
	w := &writer{}
	w.line("// go get go.mongodb.org/mongo-driver/v2")
	w.line("package main").line("")
	w.line("import (").line("\t\"context\"").line("\t\"fmt\"").line("\t\"log\"").line("\t\"os\"").line("")
	w.line("\t\"go.mongodb.org/mongo-driver/v2/bson\"").line("\t\"go.mongodb.org/mongo-driver/v2/mongo\"")
	w.line("\t\"go.mongodb.org/mongo-driver/v2/mongo/options\"")
	w.line(")").line("")
	w.line("func main() {")
	w.line("\tctx := context.Background()")
	w.line("\t// MONGODB_URI is your connection string, e.g. mongodb://user:password@host:27017")
	w.line("\tclient, err := mongo.Connect(options.Client().ApplyURI(os.Getenv(\"MONGODB_URI\")))")
	w.line("\tif err != nil {").line("\t\tlog.Fatal(err)").line("\t}")
	w.line("\tdefer func() { _ = client.Disconnect(ctx) }()").line("")
	w.line("\tcollection := client.Database(%s).Collection(%s)", goQuote(spec.Database), goQuote(spec.Collection)).line("")
	parse := func(name, kind, text string) {
		w.line("\tvar %s %s", name, kind)
		w.line("\tif err := bson.UnmarshalExtJSON([]byte(%s), false, &%s); err != nil {", goQuote(text), name)
		w.line("\t\tlog.Fatal(err)").line("\t}")
	}
	var cursor string
	if spec.Pipeline != "" {
		w.line("\tvar wrapper struct {").line("\t\tPipeline []bson.D `bson:\"pipeline\"`").line("\t}")
		w.line("\tif err := bson.UnmarshalExtJSON([]byte(%s), false, &wrapper); err != nil {", goQuote(`{"pipeline": `+spec.Pipeline+`}`))
		w.line("\t\tlog.Fatal(err)").line("\t}").line("")
		cursor = "collection.Aggregate(ctx, wrapper.Pipeline)"
	} else {
		if spec.Filter == "" {
			w.line("\tfilter := bson.D{}")
		} else {
			parse("filter", "bson.D", spec.Filter)
		}
		opts := ""
		if spec.Projection != "" {
			parse("projection", "bson.D", spec.Projection)
			opts += ".SetProjection(projection)"
		}
		if spec.Sort != "" {
			parse("sort", "bson.D", spec.Sort)
			opts += ".SetSort(sort)"
		}
		if spec.Limit > 0 {
			opts += ".SetLimit(" + strconv.FormatInt(spec.Limit, 10) + ")"
		}
		w.line("")
		cursor = "collection.Find(ctx, filter"
		if opts != "" {
			cursor += ", options.Find()" + opts
		}
		cursor += ")"
	}
	w.line("\tcursor, err := %s", cursor)
	w.line("\tif err != nil {").line("\t\tlog.Fatal(err)").line("\t}")
	w.line("\tdefer func() { _ = cursor.Close(ctx) }()").line("")
	w.line("\tfor cursor.Next(ctx) {")
	w.line("\t\tvar document bson.M")
	w.line("\t\tif err := cursor.Decode(&document); err != nil {").line("\t\t\tlog.Fatal(err)").line("\t\t}")
	w.line("\t\tfmt.Println(document)").line("\t}")
	w.line("\tif err := cursor.Err(); err != nil {").line("\t\tlog.Fatal(err)").line("\t}")
	w.line("}")
	return w.String()
}

func mongoPython(spec MongoSpec) string {
	w := &writer{}
	w.line("# pip install pymongo")
	w.line("import os").line("")
	w.line("from bson import json_util").line("from pymongo import MongoClient").line("")
	w.line("# MONGODB_URI is your connection string, e.g. mongodb://user:password@host:27017")
	w.line("client = MongoClient(os.environ[\"MONGODB_URI\"])")
	w.line("collection = client[%s][%s]", jsonQuote(spec.Database), jsonQuote(spec.Collection)).line("")
	if spec.Pipeline != "" {
		w.line("pipeline = json_util.loads(%s)", jsonQuote(spec.Pipeline))
		w.line("cursor = collection.aggregate(pipeline)")
	} else {
		filter := "{}"
		if spec.Filter != "" {
			filter = "json_util.loads(" + jsonQuote(spec.Filter) + ")"
		}
		w.line("filter = %s", filter)
		args := "filter"
		if spec.Projection != "" {
			w.line("projection = json_util.loads(%s)", jsonQuote(spec.Projection))
			args += ", projection"
		}
		w.line("cursor = collection.find(%s)", args)
		if spec.Sort != "" {
			w.line("cursor = cursor.sort(list(json_util.loads(%s).items()))", jsonQuote(spec.Sort))
		}
		if spec.Limit > 0 {
			w.line("cursor = cursor.limit(%d)", spec.Limit)
		}
	}
	w.line("").line("for document in cursor:").line("    print(document)")
	return w.String()
}

func mongoJava(spec MongoSpec) string {
	w := &writer{}
	w.line("// Maven: org.mongodb:mongodb-driver-sync")
	w.line("import com.mongodb.client.FindIterable;").line("import com.mongodb.client.MongoClient;").line("import com.mongodb.client.MongoClients;")
	w.line("import com.mongodb.client.MongoCollection;").line("import org.bson.BsonArray;").line("import org.bson.BsonDocument;")
	w.line("import org.bson.Document;").line("import java.util.List;").line("")
	w.line("public class Query {")
	w.line("    public static void main(String[] args) {")
	w.line("        // MONGODB_URI is your connection string, e.g. mongodb://user:password@host:27017")
	w.line("        try (MongoClient client = MongoClients.create(System.getenv(\"MONGODB_URI\"))) {")
	w.line("            MongoCollection<Document> collection = client.getDatabase(%s).getCollection(%s);", jsonQuote(spec.Database), jsonQuote(spec.Collection))
	if spec.Pipeline != "" {
		w.line("            List<BsonDocument> pipeline = BsonArray.parse(%s).stream()", jsonQuote(spec.Pipeline))
		w.line("                    .map(stage -> stage.asDocument()).toList();")
		w.line("            for (Document document : collection.aggregate(pipeline)) {")
	} else {
		filter := "new BsonDocument()"
		if spec.Filter != "" {
			filter = "BsonDocument.parse(" + jsonQuote(spec.Filter) + ")"
		}
		w.line("            FindIterable<Document> found = collection.find(%s)", filter)
		if spec.Projection != "" {
			w.line("                    .projection(BsonDocument.parse(%s))", jsonQuote(spec.Projection))
		}
		if spec.Sort != "" {
			w.line("                    .sort(BsonDocument.parse(%s))", jsonQuote(spec.Sort))
		}
		if spec.Limit > 0 {
			w.line("                    .limit(%d)", spec.Limit)
		}
		w.line("                    ;")
		w.line("            for (Document document : found) {")
	}
	w.line("                System.out.println(document.toJson());").line("            }")
	w.line("        }").line("    }").line("}")
	return w.String()
}

func mongoPHP(spec MongoSpec) string {
	w := &writer{}
	w.line("<?php")
	w.line("// composer require mongodb/mongodb")
	w.line("require __DIR__ . '/vendor/autoload.php';").line("")
	w.line("use MongoDB\\BSON\\Document;").line("")
	w.line("// MONGODB_URI is your connection string, e.g. mongodb://user:password@host:27017")
	w.line("$client = new MongoDB\\Client(getenv('MONGODB_URI'));")
	w.line("$collection = $client->selectCollection(%s, %s);", phpQuote(spec.Database), phpQuote(spec.Collection)).line("")
	if spec.Pipeline != "" {
		w.line("$pipeline = Document::fromJSON(%s)", phpQuote(`{"pipeline": `+spec.Pipeline+`}`))
		w.line("    ->toPHP(['root' => 'array', 'document' => 'array', 'array' => 'array'])['pipeline'];")
		w.line("$cursor = $collection->aggregate($pipeline);")
	} else {
		filter := "[]"
		if spec.Filter != "" {
			filter = "Document::fromJSON(" + phpQuote(spec.Filter) + ")"
		}
		w.line("$filter = %s;", filter)
		w.line("$options = [];")
		if spec.Projection != "" {
			w.line("$options['projection'] = Document::fromJSON(%s);", phpQuote(spec.Projection))
		}
		if spec.Sort != "" {
			w.line("$options['sort'] = Document::fromJSON(%s);", phpQuote(spec.Sort))
		}
		if spec.Limit > 0 {
			w.line("$options['limit'] = %d;", spec.Limit)
		}
		w.line("$cursor = $collection->find($filter, $options);")
	}
	w.line("").line("foreach ($cursor as $document) {").line("    echo MongoDB\\BSON\\Document::fromPHP($document)->toRelaxedExtendedJSON(), PHP_EOL;").line("}")
	return w.String()
}

func mongoNode(spec MongoSpec, typed bool) string {
	w := &writer{}
	w.line("// npm install mongodb bson")
	if typed {
		w.line("import { MongoClient } from \"mongodb\";").line("import { EJSON } from \"bson\";")
	} else {
		w.line("const { MongoClient } = require(\"mongodb\");").line("const { EJSON } = require(\"bson\");")
	}
	w.line("")
	bang := ""
	if typed {
		bang = "!"
	}
	w.line("async function main() {")
	w.line("  // MONGODB_URI is your connection string, e.g. mongodb://user:password@host:27017")
	w.line("  const client = new MongoClient(process.env.MONGODB_URI%s);", bang)
	w.line("  try {")
	w.line("    const collection = client.db(%s).collection(%s);", jsonQuote(spec.Database), jsonQuote(spec.Collection))
	if spec.Pipeline != "" {
		w.line("    const pipeline = EJSON.parse(%s);", jsonQuote(spec.Pipeline))
		w.line("    const documents = await collection.aggregate(pipeline).toArray();")
	} else {
		filter := "{}"
		if spec.Filter != "" {
			filter = "EJSON.parse(" + jsonQuote(spec.Filter) + ")"
		}
		w.line("    const filter = %s;", filter)
		options := ""
		if spec.Projection != "" {
			options += "projection: EJSON.parse(" + jsonQuote(spec.Projection) + "), "
		}
		if spec.Sort != "" {
			options += "sort: EJSON.parse(" + jsonQuote(spec.Sort) + "), "
		}
		if spec.Limit > 0 {
			options += fmt.Sprintf("limit: %d, ", spec.Limit)
		}
		if options == "" {
			w.line("    const documents = await collection.find(filter).toArray();")
		} else {
			w.line("    const documents = await collection.find(filter, { %s}).toArray();", options[:len(options)-1])
		}
	}
	w.line("    for (const document of documents) {").line("      console.log(document);").line("    }")
	w.line("  } finally {").line("    await client.close();").line("  }").line("}").line("")
	w.line("main().catch((error) => {").line("  console.error(error);").line("  process.exit(1);").line("});")
	return w.String()
}
