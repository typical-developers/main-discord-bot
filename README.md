# Typical Developers Discord Bot
Open-sourced code for the Typical Developers Discord bot, used in relating Typical Developers servers. There is no documentation except for inside of the code itself; this is for those who want to look at or use the bot's code and add new features to it. Feedback is very much appreciated!

## Licensing
All code for the bot is licensed under the [GNU General Public License v3.0](https://github.com/typical-developers/main-discord-bot/blob/main/LICENSE) license. Please refer to the LICENSE file for more information regarding rights and limitations.

TL;DR: You are allowed to do whatever with the code (modify, sell, redistribute, etc) as long as you allow others to do the same with yours.

## Resources
- [Typical Developers Discord Server](https://discord.gg/typical)

# Database
## Internal Methods
sqlc is used to generate internal methods used for the database. sqlc was chosen since it will error if queries have anything that do not match the schema, making database development easier. To update the schema's generation, simply run the command below:
```
sqlc generate -f internal/database/sqlc.yaml
```
## Migrations
goose is used to generate and run migrations for the database. Please refer to [goose's documentation](https://pressly.github.io/goose/documentation/annotations) for more information on how it works.
### Creating Migrations
```
goose -dir ./internal/database/migrations create {MIGRATION_NAME} sql
```
### Running `up` Migrations
> [!NOTE]
> Both `GOOSE_DRIVER` and `GOOSE_DBSTRING` must be set when running this command.
> ```env
> GOOSE_DRIVER=postgres
> GOOSE_DBSTRING=postgres://admin:admin@localhost:5432/admin_db
> ```
```bash
goose -dir ./internal/database/migrations up
```