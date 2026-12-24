module RouteTest exposing (suite)

import Expect
import Route exposing (Route(..))
import Test exposing (Test, describe, test)
import Text
import Url


parse : String -> Maybe Route
parse path =
    Url.fromString ("http://admin.test" ++ path) |> Maybe.andThen Route.fromUrl


suite : Test
suite =
    describe "Route and Text"
        [ test "every address the app links to comes back as itself" <|
            \_ ->
                [ Overview, NewEvent, EditEvent 12, Gallery ]
                    |> List.map (\r -> parse (Route.toString r))
                    |> Expect.equal [ Just Overview, Just NewEvent, Just (EditEvent 12), Just Gallery ]
        , test "with or without the trailing slash" <|
            \_ -> List.map parse [ "/admin", "/admin/", "/admin/galleri/" ] |> Expect.equal [ Just Overview, Just Overview, Just Gallery ]
        , test "unknown addresses are not guessed" <|
            \_ -> List.map parse [ "/admin/arrangementer/x", "/admin/nope", "/" ] |> Expect.equal [ Nothing, Nothing, Nothing ]

        -- Every code in docs/admin-api.md has its own words; a code that falls
        -- through to the generic text means the contract and the app drifted.
        , test "every documented error code has its own message" <|
            \_ ->
                [ "not_found", "invalid_date", "invalid_time", "skipped_time", "slug_invalid", "slug_required", "slug_reserved", "slug_taken", "slug_frozen", "end_before_start", "run_too_long", "extra_date", "ticket_url", "title_required", "start_required", "main_photo_required", "alt_required", "duplicate_photo", "crop_outside", "crop_aspect", "crop_too_small", "too_large", "unsupported_type", "damaged", "too_small", "too_narrow", "photographer_name_required", "photographer_url", "photographer_name_taken", "too_many_pixels", "conflict", "forbidden", "wrong_host", "cross_origin", "bad_request", "crop_kind" ]
                    |> List.filter (\code -> Text.problem { code = code, field = Nothing, photoId = Nothing } == Text.uploadFailure "")
                    |> Expect.equal []
        , describe "the help under the address" <|
            let
                help made title titleSaved =
                    Text.address { site = "https://aspargesgaarden.no", year = "2026", slug = "", made = made, title = title, titleSaved = titleSaved }
            in
            [ test "names the address the saved title made" <|
                \_ -> help (Just "julemarked") "Julemarked" True |> String.startsWith "Lages av tittelen: aspargesgaarden.no/arrangementer/2026/julemarked." |> Expect.equal True

            -- A title such as "Galleri" or "2026", or another event's
            -- address that year, saves the draft with none: saving again
            -- will not make one.
            , test "says when the saved title made none" <|
                \_ -> help (Just "") "Galleri" True |> String.startsWith "Det går ikke å lage en adresse av denne tittelen" |> Expect.equal True
            , test "an unsaved or empty title is made on save" <|
                \_ ->
                    [ help (Just "") "Galleri 2" False, help (Just "") "" True, help Nothing "Julemarked" True ]
                        |> List.all (String.startsWith "Lages av tittelen når du lagrer")
                        |> Expect.equal True
            ]
        ]
